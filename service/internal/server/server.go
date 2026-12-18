// Package server is the HTTP side: the Playnite extension's endpoint and a few operational ones.
package server

import (
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danieles/acquired-taste/service/internal/igdb"
	"github.com/danieles/acquired-taste/service/internal/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Catalogue is what the server needs of the catalogue: a way to ask for a run.
type Catalogue interface{ Kick() }

type Server struct {
	db        *pgxpool.Pool
	token     string
	catalogue Catalogue    // nil when IGDB isn't configured
	igdb      *igdb.Client // nil when IGDB isn't configured
}

// An export is a few hundred KB; this leaves room for a library many times the size.
const maxExport = 64 << 20

// New builds the handler. The extension's endpoints check the bearer token here; everything else
// (the web app and its API) sits behind the reverse proxy's login, which Traefik puts in front of
// every path but these.
func New(db *pgxpool.Pool, ingestToken string, catalogue Catalogue, client *igdb.Client) http.Handler {
	s := &Server{db: db, token: ingestToken, catalogue: catalogue, igdb: client}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("POST /api/library", s.withToken(s.receiveLibrary))
	mux.HandleFunc("GET /api/library/labels", s.withToken(s.pendingLabels))
	mux.HandleFunc("POST /api/catalogue/run", s.withToken(s.runCatalogue))

	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/queue", s.queue)
	mux.HandleFunc("GET /api/discover", s.discover)
	mux.HandleFunc("GET /api/search", s.search)
	mux.HandleFunc("GET /api/ratings", s.recentRatings)
	mux.HandleFunc("PUT /api/ratings/{id}", s.putRating)
	mux.HandleFunc("DELETE /api/ratings/{id}", s.deleteRating)
	mux.Handle("GET /", web.Handler())
	return mux
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.Ping(ctx); err != nil {
		http.Error(w, "database unreachable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

// withToken lets a request through only with the ingest token as a bearer token.
func (s *Server) withToken(next http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + s.token)
	return func(w http.ResponseWriter, r *http.Request) {
		got := []byte(strings.TrimSpace(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(got, want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// receiveLibrary stores an export from the Playnite extension whole, then asks the catalogue to
// look at it. Same contract as the n8n webhook it replaces: JSON body, optionally gzipped, answer
// 201 with the row's id and the number of games.
func (s *Server) receiveLibrary(w http.ResponseWriter, r *http.Request) {
	var body io.Reader = http.MaxBytesReader(w, r.Body, maxExport)
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		z, err := gzip.NewReader(body)
		if err != nil {
			http.Error(w, "bad gzip body", http.StatusBadRequest)
			return
		}
		defer z.Close()
		body = io.LimitReader(z, maxExport)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "export too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "could not read the body", http.StatusBadRequest)
		return
	}

	var head struct {
		Schema     int               `json:"Schema"`
		ExportedAt *string           `json:"ExportedAt"`
		Reason     *string           `json:"Reason"`
		Machine    *string           `json:"Machine"`
		Games      []json.RawMessage `json:"Games"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		http.Error(w, "body is not a library export: "+err.Error(), http.StatusBadRequest)
		return
	}
	if head.Games == nil {
		http.Error(w, "body is not a library export: no Games", http.StatusBadRequest)
		return
	}

	var id int64
	err = s.db.QueryRow(r.Context(), `
insert into library_exports (exported_at, reason, machine, schema_version, game_count, payload)
values ($1::timestamptz, $2, $3, $4, $5, $6::jsonb)
returning id`, head.ExportedAt, head.Reason, head.Machine, head.Schema, len(head.Games), string(raw)).Scan(&id)
	if err != nil {
		slog.Error("store export", "err", err)
		http.Error(w, "could not store the export", http.StatusInternalServerError)
		return
	}
	// Web ratings the extension has written into Playnite stop being pending: Playnite is the
	// source of truth for them again. A rating without a status or a score leaves Playnite's as
	// they were (see pendingLabels), so only what it does say must match.
	if tag, err := s.db.Exec(r.Context(), `
update ratings r set synced_at = now()
from playnite_labels p
where p.igdb_id = r.igdb_id and r.synced_at is null
  and (r.status is null or p.status is not distinct from r.status)
  and (r.score is null or p.score is not distinct from r.score)
  and p.interest is not distinct from r.interest`); err != nil {
		slog.Warn("mark ratings synced", "err", err)
	} else if n := tag.RowsAffected(); n > 0 {
		slog.Info("ratings now in playnite", "count", n)
	}
	slog.Info("export received", "id", id, "games", len(head.Games), "reason", deref(head.Reason), "machine", deref(head.Machine))
	if s.catalogue != nil {
		s.catalogue.Kick()
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "games": len(head.Games)})
}

func (s *Server) runCatalogue(w http.ResponseWriter, r *http.Request) {
	if s.catalogue == nil {
		http.Error(w, "the catalogue needs IGDB_CLIENT_ID and IGDB_CLIENT_SECRET", http.StatusServiceUnavailable)
		return
	}
	s.catalogue.Kick()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
