package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danieles/acquired-taste/service/internal/igdb"
)

// Card is a game as the web app shows it: enough to recognise it and judge it.
type Card struct {
	IGDBID     int64    `json:"igdb_id"`
	Name       string   `json:"name"`
	Cover      *string  `json:"cover"` // IGDB image id
	Year       *int     `json:"year"`
	Critics    *int     `json:"critics,omitempty"` // IGDB's critics score, 0-100
	Genres     []string `json:"genres"`
	Platforms  []string `json:"platforms,omitempty"`
	Hours      *float64 `json:"hours,omitempty"`
	LastPlayed *string  `json:"last_played,omitempty"`
	Sources    []string `json:"sources,omitempty"`
	InLibrary  bool     `json:"in_library"`
	Status     *string  `json:"status"`
	Score      *int     `json:"score"`
	Interest   *string  `json:"interest"`
	PlayedOn   *string  `json:"played_on,omitempty"`
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	var out struct {
		Library        int `json:"library"`
		LibraryLabeled int `json:"library_labeled"`
		Elsewhere      int `json:"elsewhere"`
		Pending        int `json:"pending"`
	}
	err := s.db.QueryRow(r.Context(), `
select count(*) filter (where not lg.hidden),
       count(*) filter (where not lg.hidden and is_labeled(l.status, l.score, l.interest)),
       (select count(*) from ratings r where not exists (select 1 from copies c where c.igdb_id = r.igdb_id)),
       (select count(*) from labels where pending)
from library_games lg left join labels l using (igdb_id)`).Scan(&out.Library, &out.LibraryLabeled, &out.Elsewhere, &out.Pending)
	if err != nil {
		serverError(w, "stats", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// queue returns library games without a judgement yet, best known first (how many ratings the
// game has on IGDB, critics and users together, the same measure as the history): a famous game
// is judged at a glance.
func (s *Server) queue(w http.ResponseWriter, r *http.Request) {
	limit := intParam(r, "limit", 20, 1, 100)
	exclude := idsParam(r, "exclude")
	rows, err := s.db.Query(r.Context(), `
select lg.igdb_id, coalesce(g.name, lg.name), g.cover_image_id, round(g.aggregated_rating)::int, extract(year from g.first_release_date)::int,
       coalesce(g.genres[1:3], '{}'), round(lg.playtime_seconds / 3600.0, 1)::float8,
       to_char(lg.last_activity, 'YYYY-MM-DD'), lg.sources, l.status, l.score, l.interest
from library_games lg
join games g using (igdb_id)
left join labels l using (igdb_id)
where not lg.hidden
  and not is_labeled(l.status, l.score, l.interest)
  and not (lg.igdb_id = any($2::bigint[]))
order by coalesce(g.rating_count, 0) + coalesce(g.aggregated_rating_count, 0) desc,
         lg.playtime_seconds desc nulls last
limit $1`, limit, exclude)
	if err != nil {
		serverError(w, "queue", err)
		return
	}
	defer rows.Close()
	cards := []Card{}
	for rows.Next() {
		c := Card{InLibrary: true}
		var hours float64
		if err := rows.Scan(&c.IGDBID, &c.Name, &c.Cover, &c.Critics, &c.Year, &c.Genres, &hours, &c.LastPlayed,
			&c.Sources, &c.Status, &c.Score, &c.Interest); err != nil {
			serverError(w, "queue", err)
			return
		}
		if hours > 0 {
			c.Hours = &hours
		}
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		serverError(w, "queue", err)
		return
	}
	writeJSON(w, http.StatusOK, cards)
}

// Platforms the history can be rebuilt from, as IGDB numbers them.
var platforms = map[int]string{
	7: "PlayStation", 8: "PlayStation 2", 9: "PlayStation 3", 48: "PlayStation 4", 167: "PlayStation 5",
	38: "PSP", 46: "PS Vita", 130: "Switch", 508: "Switch 2", 5: "Wii", 41: "Wii U", 21: "GameCube",
	4: "Nintendo 64", 19: "SNES", 18: "NES", 33: "Game Boy", 22: "Game Boy Color", 24: "Game Boy Advance",
	20: "Nintendo DS", 37: "Nintendo 3DS", 11: "Xbox", 12: "Xbox 360", 49: "Xbox One", 169: "Xbox Series", 6: "PC",
}

// discover lists a platform's best-known games, for rebuilding years of history by recognition
// rather than recall. Games already judged are left out.
func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	if s.igdb == nil {
		http.Error(w, "IGDB non configurato", http.StatusServiceUnavailable)
		return
	}
	platform := intParam(r, "platform", 0, 0, 100000)
	name, ok := platforms[platform]
	if !ok {
		http.Error(w, "piattaforma sconosciuta", http.StatusBadRequest)
		return
	}
	offset := intParam(r, "offset", 0, 0, 5000)
	body := fmt.Sprintf("fields name,cover.image_id,first_release_date,genres.name; "+
		"where platforms = (%d) & game_type = (0,4,8,9,10) & total_rating_count > 2; "+
		"sort total_rating_count desc; limit 50; offset %d;", platform, offset)
	cards, err := s.igdbCards(r.Context(), body)
	if err != nil {
		serverError(w, "discover", err)
		return
	}
	for i := range cards {
		cards[i].PlayedOn = &name
	}
	cards, err = s.withLabels(r.Context(), cards, true)
	if err != nil {
		serverError(w, "discover", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards, "next_offset": offset + 50})
}

// search finds any game on IGDB, for the ones the history pages won't show.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	if s.igdb == nil {
		http.Error(w, "IGDB non configurato", http.StatusServiceUnavailable)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		writeJSON(w, http.StatusOK, []Card{})
		return
	}
	body := fmt.Sprintf("search %s; fields name,cover.image_id,first_release_date,genres.name,platforms.abbreviation; "+
		"where game_type = (0,4,8,9,10,11); limit 20;", igdb.Quote(q))
	cards, err := s.igdbCards(r.Context(), body)
	if err != nil {
		serverError(w, "search", err)
		return
	}
	cards, err = s.withLabels(r.Context(), cards, false)
	if err != nil {
		serverError(w, "search", err)
		return
	}
	writeJSON(w, http.StatusOK, cards)
}

func (s *Server) igdbCards(ctx context.Context, body string) ([]Card, error) {
	var res []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Cover *struct {
			ImageID string `json:"image_id"`
		} `json:"cover"`
		FirstReleaseDate *int64 `json:"first_release_date"`
		Genres           []struct {
			Name string `json:"name"`
		} `json:"genres"`
		Platforms []struct {
			Abbreviation string `json:"abbreviation"`
		} `json:"platforms"`
	}
	if err := s.igdb.Query(ctx, "games", body, &res); err != nil {
		return nil, err
	}
	cards := make([]Card, 0, len(res))
	for _, g := range res {
		c := Card{IGDBID: g.ID, Name: g.Name, Genres: []string{}}
		if g.Cover != nil && g.Cover.ImageID != "" {
			c.Cover = &g.Cover.ImageID
		}
		if g.FirstReleaseDate != nil {
			y := time.Unix(*g.FirstReleaseDate, 0).UTC().Year()
			c.Year = &y
		}
		for i, gn := range g.Genres {
			if i == 3 {
				break
			}
			c.Genres = append(c.Genres, gn.Name)
		}
		for _, p := range g.Platforms {
			if p.Abbreviation != "" {
				c.Platforms = append(c.Platforms, p.Abbreviation)
			}
		}
		cards = append(cards, c)
	}
	return cards, nil
}

// withLabels fills in what's already known of each game: whether it's in the library and its
// judgement. With dropLabeled, games already judged are left out.
func (s *Server) withLabels(ctx context.Context, cards []Card, dropLabeled bool) ([]Card, error) {
	ids := make([]int64, len(cards))
	for i, c := range cards {
		ids[i] = c.IGDBID
	}
	rows, err := s.db.Query(ctx, `
select id, exists (select 1 from copies c where c.igdb_id = id), l.status, l.score, l.interest,
       coalesce(is_labeled(l.status, l.score, l.interest), false)
from unnest($1::bigint[]) as id left join labels l on l.igdb_id = id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type known struct {
		inLibrary, labeled bool
		status, interest   *string
		score              *int
	}
	byID := map[int64]known{}
	for rows.Next() {
		var id int64
		var k known
		if err := rows.Scan(&id, &k.inLibrary, &k.status, &k.score, &k.interest, &k.labeled); err != nil {
			return nil, err
		}
		byID[id] = k
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := cards[:0]
	for _, c := range cards {
		k := byID[c.IGDBID]
		if dropLabeled && k.labeled {
			continue
		}
		c.InLibrary, c.Status, c.Score, c.Interest = k.inLibrary, k.status, k.score, k.interest
		out = append(out, c)
	}
	return out, nil
}

func (s *Server) recentRatings(w http.ResponseWriter, r *http.Request) {
	limit := intParam(r, "limit", 30, 1, 200)
	rows, err := s.db.Query(r.Context(), `
select r.igdb_id, coalesce(g.name, '#' || r.igdb_id), g.cover_image_id, extract(year from g.first_release_date)::int,
       coalesce(g.genres[1:3], '{}'), r.status, r.score, r.interest, r.played_on,
       exists (select 1 from copies c where c.igdb_id = r.igdb_id)
from ratings r left join games g using (igdb_id)
order by r.updated_at desc limit $1`, limit)
	if err != nil {
		serverError(w, "ratings", err)
		return
	}
	defer rows.Close()
	cards := []Card{}
	for rows.Next() {
		var c Card
		if err := rows.Scan(&c.IGDBID, &c.Name, &c.Cover, &c.Year, &c.Genres, &c.Status, &c.Score, &c.Interest,
			&c.PlayedOn, &c.InLibrary); err != nil {
			serverError(w, "ratings", err)
			return
		}
		cards = append(cards, c)
	}
	writeJSON(w, http.StatusOK, cards)
}

var (
	validStatus   = map[string]bool{"not_played": true, "tried": true, "playing": true, "finished": true, "abandoned": true}
	validInterest = map[string]bool{"yes": true, "maybe": true, "no": true}
)

func (s *Server) putRating(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "id non valido", http.StatusBadRequest)
		return
	}
	var in struct {
		Status   *string `json:"status"`
		Score    *int    `json:"score"`
		Interest *string `json:"interest"`
		PlayedOn *string `json:"played_on"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		http.Error(w, "corpo non valido", http.StatusBadRequest)
		return
	}
	switch {
	case in.Status != nil && !validStatus[*in.Status]:
		http.Error(w, "stato non valido", http.StatusBadRequest)
		return
	case in.Score != nil && (*in.Score < 0 || *in.Score > 100):
		http.Error(w, "voto fuori scala", http.StatusBadRequest)
		return
	case in.Interest != nil && !validInterest[*in.Interest]:
		http.Error(w, "interesse non valido", http.StatusBadRequest)
		return
	case in.Status == nil && in.Score == nil && in.Interest == nil:
		http.Error(w, "niente da salvare", http.StatusBadRequest)
		return
	}
	_, err = s.db.Exec(r.Context(), `
insert into ratings (igdb_id, status, score, interest, played_on, updated_at, synced_at)
values ($1, $2, $3, $4, $5, now(), null)
on conflict (igdb_id) do update set
  status = excluded.status, score = excluded.score, interest = excluded.interest,
  played_on = coalesce(excluded.played_on, ratings.played_on), updated_at = now(), synced_at = null`,
		id, in.Status, in.Score, in.Interest, in.PlayedOn)
	if err != nil {
		serverError(w, "save rating", err)
		return
	}
	if s.catalogue != nil {
		s.catalogue.Kick() // fetches the description of a game new to the database
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteRating(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "id non valido", http.StatusBadRequest)
		return
	}
	if _, err := s.db.Exec(r.Context(), `delete from ratings where igdb_id = $1`, id); err != nil {
		serverError(w, "delete rating", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error(what, "err", err)
	http.Error(w, "errore del server: "+what, http.StatusInternalServerError)
}

func intParam(r *http.Request, name string, fallback, lo, hi int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return fallback
	}
	return max(lo, min(hi, v))
}

func idsParam(r *http.Request, name string) []int64 {
	out := []int64{}
	for _, part := range strings.Split(r.URL.Query().Get(name), ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
			out = append(out, id)
		}
	}
	return out
}
