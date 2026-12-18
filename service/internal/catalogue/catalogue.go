// Package catalogue turns Playnite's copies into games: every copy in the newest export gets an
// IGDB game, and every game its description (genres, themes, modes, critics, similar games…).
//
// Three ways to match, most certain first:
//  1. store-id: IGDB knows the store's ID (Steam, GOG: ~95% of those copies);
//  2. library-name: same normalized title as a copy already matched by ID (the Epic copy of a game
//     also owned on Steam);
//  3. igdb-search: IGDB's search, taken only when a result's normalized title is identical.
//     Anything less certain stays unmatched, with the candidates kept for a look by hand. No
//     prefix or fuzzy matching: a remake shares its title's start with the original.
//
// Incremental: a matched copy is left alone, an unmatched one is tried again after 30 days, a
// game's description is refreshed after 30 days, and a copy matched by hand (method 'manual') is
// never touched.
package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danieles/acquired-taste/service/internal/igdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

// IGDB's external_game_source IDs for the stores whose IDs it knows well enough.
var storeSources = map[string]int{"Steam": 1, "Steam Family Sharing": 1, "GOG": 5}

type Catalogue struct {
	db   *pgxpool.Pool
	igdb *igdb.Client
	kick chan struct{}
	mu   sync.Mutex
}

func New(db *pgxpool.Pool, client *igdb.Client) *Catalogue {
	return &Catalogue{db: db, igdb: client, kick: make(chan struct{}, 1)}
}

// Kick asks for a run soon. Kicks while one is pending fold into it.
func (c *Catalogue) Kick() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// Loop runs the catalogue when kicked and every `every`, until ctx ends. A run started by a kick
// waits a few seconds, so an export and its retry make one run.
func (c *Catalogue) Loop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.kick:
			time.Sleep(5 * time.Second)
		case <-t.C:
		}
		if _, err := c.Run(ctx); err != nil {
			slog.Error("catalogue", "err", err)
		}
	}
}

type Stats struct {
	ByStoreID   int `json:"by_store_id"`
	ByLibrary   int `json:"by_library_title"`
	BySearch    int `json:"by_search"`
	Unmatched   int `json:"unmatched"`
	Described   int `json:"described"`
	SearchError int `json:"search_errors"`
}

// Run does one full pass. Only one runs at a time.
func (c *Catalogue) Run(ctx context.Context) (Stats, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	start := time.Now()
	var s Stats
	var err error
	if s.ByStoreID, err = c.matchByStoreID(ctx); err != nil {
		return s, fmt.Errorf("by store id: %w", err)
	}
	var todo []openCopy
	if s.ByLibrary, todo, err = c.matchByLibraryTitle(ctx); err != nil {
		return s, fmt.Errorf("by library title: %w", err)
	}
	if s.BySearch, s.Unmatched, s.SearchError, err = c.matchBySearch(ctx, todo); err != nil {
		return s, fmt.Errorf("by search: %w", err)
	}
	if s.Described, err = c.describe(ctx); err != nil {
		return s, fmt.Errorf("describe: %w", err)
	}
	slog.Info("catalogue done", "took", time.Since(start).Round(time.Second).String(),
		"by_store_id", s.ByStoreID, "by_library_title", s.ByLibrary, "by_search", s.BySearch,
		"unmatched", s.Unmatched, "described", s.Described, "search_errors", s.SearchError)
	return s, nil
}

// copyRow is what lands in the copies table.
type copyRow struct {
	CopyID     string          `json:"copy_id"`
	Source     string          `json:"source"`
	StoreID    *string         `json:"store_id"`
	Name       string          `json:"name"`
	IGDBID     *int64          `json:"igdb_id"`
	Method     string          `json:"method"`
	Confidence *float64        `json:"confidence"`
	Candidates json.RawMessage `json:"candidates"`
}

const saveCopiesSQL = `
insert into copies (copy_id, source, store_id, name, igdb_id, method, confidence, candidates, tried_at)
select x.copy_id, x.source, x.store_id, x.name, x.igdb_id, x.method, x.confidence, x.candidates, now()
from jsonb_to_recordset($1::jsonb) as x(copy_id uuid, source text, store_id text, name text,
     igdb_id bigint, method text, confidence real, candidates jsonb)
on conflict (copy_id) do update
  set igdb_id = excluded.igdb_id, method = excluded.method, confidence = excluded.confidence,
      candidates = excluded.candidates, name = excluded.name, tried_at = now()
  where copies.method is distinct from 'manual'`

func (c *Catalogue) saveCopies(ctx context.Context, rows []copyRow) error {
	if len(rows) == 0 {
		return nil
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = c.db.Exec(ctx, saveCopiesSQL, string(data))
	return err
}

// --- 1. By store ID -------------------------------------------------------------------------

func (c *Catalogue) matchByStoreID(ctx context.Context) (int, error) {
	rows, err := c.db.Query(ctx, `
select l.copy_id::text, l.source, l.store_id, l.name
from latest_copies l left join copies c using (copy_id)
where l.store_id is not null
  and l.source = any($1)
  and (c.copy_id is null or (c.igdb_id is null and c.tried_at < now() - interval '30 days'))`,
		keys(storeSources))
	if err != nil {
		return 0, err
	}
	type todo struct{ id, source, storeID, name string }
	var copies []todo
	for rows.Next() {
		var t todo
		if err := rows.Scan(&t.id, &t.source, &t.storeID, &t.name); err != nil {
			return 0, err
		}
		copies = append(copies, t)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	uidsBySource := map[int][]string{}
	seen := map[string]bool{}
	for _, t := range copies {
		src := storeSources[t.source]
		key := fmt.Sprint(src, ":", t.storeID)
		if !seen[key] {
			seen[key] = true
			uidsBySource[src] = append(uidsBySource[src], t.storeID)
		}
	}
	found := map[string]int64{}
	for src, uids := range uidsBySource {
		for _, chunk := range chunks(uids, 400) {
			quoted := make([]string, len(chunk))
			for i, u := range chunk {
				quoted[i] = igdb.Quote(u)
			}
			body := fmt.Sprintf("fields uid,game,external_game_source; where external_game_source = %d & uid = (%s); limit 500;",
				src, strings.Join(quoted, ","))
			var res []struct {
				UID    string `json:"uid"`
				Game   int64  `json:"game"`
				Source int    `json:"external_game_source"`
			}
			if err := c.igdb.Query(ctx, "external_games", body, &res); err != nil {
				return 0, err
			}
			for _, r := range res {
				found[fmt.Sprint(r.Source, ":", r.UID)] = r.Game
			}
		}
	}

	var out []copyRow
	for _, t := range copies {
		game, ok := found[fmt.Sprint(storeSources[t.source], ":", t.storeID)]
		if !ok {
			continue // left to the title stages
		}
		storeID := t.storeID
		out = append(out, copyRow{CopyID: t.id, Source: t.source, StoreID: &storeID, Name: t.name,
			IGDBID: &game, Method: "store-id", Confidence: ptr(1.0)})
	}
	return len(out), c.saveCopies(ctx, out)
}

// --- 2. By a title already matched in the library ---------------------------------------------

type openCopy struct {
	CopyID   string  `json:"copy_id"`
	Source   string  `json:"source"`
	StoreID  *string `json:"store_id"`
	Name     string  `json:"name"`
	NormName string  `json:"norm_name"`
}

func (c *Catalogue) matchByLibraryTitle(ctx context.Context) (int, []openCopy, error) {
	var n int
	var data []byte
	err := c.db.QueryRow(ctx, `
with known as (
  select distinct on (l.norm_name) l.norm_name, c.igdb_id
  from latest_copies l join copies c using (copy_id)
  where c.igdb_id is not null and c.method in ('store-id', 'manual') and l.norm_name <> ''
  order by l.norm_name, c.method desc),
open as (
  select l.* from latest_copies l left join copies c using (copy_id)
  where l.norm_name <> ''
    and (c.copy_id is null or (c.igdb_id is null and c.tried_at < now() - interval '30 days'))),
saved as (
  insert into copies (copy_id, source, store_id, name, igdb_id, method, confidence)
  select o.copy_id, o.source, o.store_id, o.name, k.igdb_id, 'library-name', 0.9
  from open o join known k using (norm_name)
  on conflict (copy_id) do update
    set igdb_id = excluded.igdb_id, method = excluded.method, confidence = excluded.confidence,
        candidates = null, tried_at = now()
    where copies.method is distinct from 'manual'
  returning copy_id),
todo as (
  select o.copy_id, o.source, o.store_id, o.name, o.norm_name from open o
  where o.copy_id not in (select copy_id from saved))
select (select count(*) from saved)::int, coalesce((select json_agg(todo) from todo), '[]'::json)`).Scan(&n, &data)
	if err != nil {
		return 0, nil, err
	}
	var todo []openCopy
	if err := json.Unmarshal(data, &todo); err != nil {
		return 0, nil, err
	}
	return n, todo, nil
}

// --- 3. By IGDB search, exact title only -----------------------------------------------------

type searchResult struct {
	ID       int64 `json:"id"`
	Name     string
	GameType *struct {
		Type string `json:"type"`
	} `json:"game_type"`
	VersionParent    *int64 `json:"version_parent"`
	FirstReleaseDate *int64 `json:"first_release_date"`
}

type candidate struct {
	ID   int64   `json:"id"`
	Name string  `json:"name"`
	Type *string `json:"type"`
}

func (c *Catalogue) matchBySearch(ctx context.Context, todo []openCopy) (matched, unmatched, failed int, err error) {
	// One search per title, not per copy: five copies of a game cost one request.
	titles := map[string]string{}
	var order []string
	for _, t := range todo {
		if _, ok := titles[t.NormName]; !ok {
			titles[t.NormName] = t.Name
			order = append(order, t.NormName)
		}
	}
	if len(order) == 0 {
		return 0, 0, 0, nil
	}

	results := make(map[string][]searchResult, len(order))
	var mu sync.Mutex
	jobs := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ { // the client paces requests; workers only hide latency
		wg.Add(1)
		go func() {
			defer wg.Done()
			for norm := range jobs {
				body := fmt.Sprintf("search %s; fields id,name,game_type.type,version_parent,parent_game,first_release_date; where platforms = (3,6,13,14); limit 10;",
					igdb.Quote(cleanForSearch(titles[norm])))
				var res []searchResult
				if err := c.igdb.Query(ctx, "games", body, &res); err != nil {
					slog.Warn("igdb search", "title", titles[norm], "err", err)
					mu.Lock()
					failed++
					mu.Unlock()
					continue
				}
				mu.Lock()
				results[norm] = res
				mu.Unlock()
			}
		}()
	}
	for _, norm := range order {
		jobs <- norm
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		return 0, 0, failed, ctx.Err()
	}

	// IGDB's names go through the same normalize_title() as the library's, in Postgres, so the two
	// sides can never drift apart.
	normOf, err := c.normalize(ctx, results)
	if err != nil {
		return 0, 0, failed, err
	}

	picked := map[string]copyRow{}
	for norm, res := range results {
		if id, ok := pick(norm, res, normOf); ok {
			picked[norm] = copyRow{IGDBID: &id, Method: "igdb-search", Confidence: ptr(0.8)}
			continue
		}
		cands := make([]candidate, 0, 5)
		for i, r := range res {
			if i == 5 {
				break
			}
			cand := candidate{ID: r.ID, Name: r.Name}
			if r.GameType != nil {
				cand.Type = &r.GameType.Type
			}
			cands = append(cands, cand)
		}
		raw, _ := json.Marshal(cands)
		picked[norm] = copyRow{Method: "unmatched", Candidates: raw}
	}

	var out []copyRow
	for _, t := range todo {
		p, ok := picked[t.NormName]
		if !ok {
			continue // the search failed: tried again next run
		}
		p.CopyID, p.Source, p.StoreID, p.Name = t.CopyID, t.Source, t.StoreID, t.Name
		if p.IGDBID != nil {
			matched++
		} else {
			unmatched++
		}
		out = append(out, p)
	}
	return matched, unmatched, failed, c.saveCopies(ctx, out)
}

func (c *Catalogue) normalize(ctx context.Context, results map[string][]searchResult) (map[string]string, error) {
	var names []string
	for _, res := range results {
		for _, r := range res {
			names = append(names, r.Name)
		}
	}
	out := map[string]string{}
	if len(names) == 0 {
		return out, nil
	}
	rows, err := c.db.Query(ctx, `select n, normalize_title(n) from unnest($1::text[]) as n`, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n, norm string
		if err := rows.Scan(&n, &norm); err != nil {
			return nil, err
		}
		out[n] = norm
	}
	return out, rows.Err()
}

// The game itself over its bundles, DLC and ports; then the original over a later version; then
// the oldest.
var typeRank = map[string]int{"Main Game": 0, "Remake": 1, "Remaster": 1, "Expanded Game": 2, "Standalone Expansion": 2, "Port": 3}

// pick returns the result whose normalized title equals the copy's, preferring the game itself.
func pick(norm string, res []searchResult, normOf map[string]string) (int64, bool) {
	var exact []searchResult
	for _, r := range res {
		if normOf[r.Name] == norm {
			exact = append(exact, r)
		}
	}
	if len(exact) == 0 {
		return 0, false
	}
	rank := func(r searchResult) int {
		if r.GameType == nil {
			return 9
		}
		if v, ok := typeRank[r.GameType.Type]; ok {
			return v
		}
		return 9
	}
	released := func(r searchResult) int64 {
		if r.FirstReleaseDate == nil {
			return 1 << 62
		}
		return *r.FirstReleaseDate
	}
	sort.SliceStable(exact, func(i, j int) bool {
		a, b := exact[i], exact[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		if (a.VersionParent != nil) != (b.VersionParent != nil) {
			return a.VersionParent == nil
		}
		return released(a) < released(b)
	})
	return exact[0].ID, true
}

func cleanForSearch(name string) string {
	return strings.NewReplacer("™", " ", "®", " ", "©", " ").Replace(name)
}

// --- 4. Describe the games -------------------------------------------------------------------

const describeFields = "name,slug,url,game_type.type,parent_game,version_parent,first_release_date,summary," +
	"genres.name,themes.name,game_modes.name,player_perspectives.name,keywords.name,franchises.name," +
	"collections.name,involved_companies.company.name,involved_companies.developer," +
	"involved_companies.publisher,similar_games,aggregated_rating,aggregated_rating_count,rating," +
	"rating_count,cover.image_id"

type named struct {
	Name string `json:"name"`
}

type igdbGame struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Slug     *string `json:"slug"`
	URL      *string `json:"url"`
	GameType *struct {
		Type string `json:"type"`
	} `json:"game_type"`
	ParentGame         *int64  `json:"parent_game"`
	VersionParent      *int64  `json:"version_parent"`
	FirstReleaseDate   *int64  `json:"first_release_date"`
	Summary            *string `json:"summary"`
	Genres             []named `json:"genres"`
	Themes             []named `json:"themes"`
	GameModes          []named `json:"game_modes"`
	PlayerPerspectives []named `json:"player_perspectives"`
	Keywords           []named `json:"keywords"`
	Franchises         []named `json:"franchises"`
	Collections        []named `json:"collections"`
	InvolvedCompanies  []struct {
		Company   named `json:"company"`
		Developer bool  `json:"developer"`
		Publisher bool  `json:"publisher"`
	} `json:"involved_companies"`
	SimilarGames          []int64  `json:"similar_games"`
	AggregatedRating      *float64 `json:"aggregated_rating"`
	AggregatedRatingCount *int     `json:"aggregated_rating_count"`
	Rating                *float64 `json:"rating"`
	RatingCount           *int     `json:"rating_count"`
	Cover                 *struct {
		ImageID string `json:"image_id"`
	} `json:"cover"`
}

type gameRow struct {
	IGDBID                int64    `json:"igdb_id"`
	Name                  string   `json:"name"`
	Slug                  *string  `json:"slug"`
	URL                   *string  `json:"url"`
	GameType              *string  `json:"game_type"`
	ParentGame            *int64   `json:"parent_game"`
	VersionParent         *int64   `json:"version_parent"`
	FirstReleaseDate      *string  `json:"first_release_date"`
	Summary               *string  `json:"summary"`
	Genres                []string `json:"genres"`
	Themes                []string `json:"themes"`
	GameModes             []string `json:"game_modes"`
	PlayerPerspectives    []string `json:"player_perspectives"`
	Keywords              []string `json:"keywords"`
	Franchises            []string `json:"franchises"`
	Collections           []string `json:"collections"`
	Developers            []string `json:"developers"`
	Publishers            []string `json:"publishers"`
	SimilarGames          []int64  `json:"similar_games"`
	AggregatedRating      *float64 `json:"aggregated_rating"`
	AggregatedRatingCount *int     `json:"aggregated_rating_count"`
	Rating                *float64 `json:"rating"`
	RatingCount           *int     `json:"rating_count"`
	CoverImageID          *string  `json:"cover_image_id"`
}

func shapeGame(g igdbGame) gameRow {
	r := gameRow{
		IGDBID: g.ID, Name: g.Name, Slug: g.Slug, URL: g.URL,
		ParentGame: g.ParentGame, VersionParent: g.VersionParent, Summary: g.Summary,
		Genres: names(g.Genres), Themes: names(g.Themes), GameModes: names(g.GameModes),
		PlayerPerspectives: names(g.PlayerPerspectives), Keywords: names(g.Keywords),
		Franchises: names(g.Franchises), Collections: names(g.Collections),
		Developers: []string{}, Publishers: []string{}, SimilarGames: g.SimilarGames,
		AggregatedRating: g.AggregatedRating, AggregatedRatingCount: g.AggregatedRatingCount,
		Rating: g.Rating, RatingCount: g.RatingCount,
	}
	if r.SimilarGames == nil {
		r.SimilarGames = []int64{}
	}
	if g.GameType != nil {
		r.GameType = &g.GameType.Type
	}
	if g.FirstReleaseDate != nil {
		d := time.Unix(*g.FirstReleaseDate, 0).UTC().Format("2006-01-02")
		r.FirstReleaseDate = &d
	}
	if g.Cover != nil && g.Cover.ImageID != "" {
		r.CoverImageID = &g.Cover.ImageID
	}
	for _, ic := range g.InvolvedCompanies {
		if ic.Company.Name == "" {
			continue
		}
		if ic.Developer {
			r.Developers = append(r.Developers, ic.Company.Name)
		}
		if ic.Publisher {
			r.Publishers = append(r.Publishers, ic.Company.Name)
		}
	}
	return r
}

const saveGamesSQL = `
insert into games (igdb_id, name, slug, url, game_type, parent_game, version_parent, first_release_date, summary,
                   genres, themes, game_modes, player_perspectives, keywords, franchises, collections, developers, publishers,
                   similar_games, aggregated_rating, aggregated_rating_count, rating, rating_count, cover_image_id, fetched_at)
select x.igdb_id, x.name, x.slug, x.url, x.game_type, x.parent_game, x.version_parent, x.first_release_date, x.summary,
       x.genres, x.themes, x.game_modes, x.player_perspectives, x.keywords, x.franchises, x.collections, x.developers, x.publishers,
       x.similar_games, x.aggregated_rating, x.aggregated_rating_count, x.rating, x.rating_count, x.cover_image_id, now()
from jsonb_to_recordset($1::jsonb) as x(igdb_id bigint, name text, slug text, url text, game_type text, parent_game bigint,
     version_parent bigint, first_release_date date, summary text, genres text[], themes text[], game_modes text[],
     player_perspectives text[], keywords text[], franchises text[], collections text[], developers text[], publishers text[],
     similar_games bigint[], aggregated_rating real, aggregated_rating_count int, rating real, rating_count int, cover_image_id text)
on conflict (igdb_id) do update set
  name = excluded.name, slug = excluded.slug, url = excluded.url, game_type = excluded.game_type,
  parent_game = excluded.parent_game, version_parent = excluded.version_parent, first_release_date = excluded.first_release_date,
  summary = excluded.summary, genres = excluded.genres, themes = excluded.themes, game_modes = excluded.game_modes,
  player_perspectives = excluded.player_perspectives, keywords = excluded.keywords, franchises = excluded.franchises,
  collections = excluded.collections, developers = excluded.developers, publishers = excluded.publishers,
  similar_games = excluded.similar_games, aggregated_rating = excluded.aggregated_rating,
  aggregated_rating_count = excluded.aggregated_rating_count, rating = excluded.rating, rating_count = excluded.rating_count,
  cover_image_id = excluded.cover_image_id, fetched_at = now()`

func (c *Catalogue) describe(ctx context.Context) (int, error) {
	rows, err := c.db.Query(ctx, `
with wanted as (
  select igdb_id from copies where igdb_id is not null
  union
  select igdb_id from ratings)  -- games rated from the web, played outside the library
select w.igdb_id
from wanted w left join games g using (igdb_id)
where g.igdb_id is null or g.fetched_at < now() - interval '30 days'`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	total := 0
	for _, chunk := range chunks(ids, 500) {
		list := make([]string, len(chunk))
		for i, id := range chunk {
			list[i] = fmt.Sprint(id)
		}
		var res []igdbGame
		body := fmt.Sprintf("fields %s; where id = (%s); limit 500;", describeFields, strings.Join(list, ","))
		if err := c.igdb.Query(ctx, "games", body, &res); err != nil {
			return total, err
		}
		out := make([]gameRow, len(res))
		for i, g := range res {
			out[i] = shapeGame(g)
		}
		if len(out) == 0 {
			continue
		}
		data, err := json.Marshal(out)
		if err != nil {
			return total, err
		}
		if _, err := c.db.Exec(ctx, saveGamesSQL, string(data)); err != nil {
			return total, err
		}
		total += len(out)
	}
	return total, nil
}

// --- helpers ---------------------------------------------------------------------------------

func names(list []named) []string {
	out := make([]string, 0, len(list))
	for _, n := range list {
		if n.Name != "" {
			out = append(out, n.Name)
		}
	}
	return out
}

func chunks[T any](list []T, size int) [][]T {
	var out [][]T
	for i := 0; i < len(list); i += size {
		end := min(i+size, len(list))
		out = append(out, list[i:end])
	}
	return out
}

func keys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func ptr[T any](v T) *T { return &v }
