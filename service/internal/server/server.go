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

	"github.com/jackc/pgx/v5/pgxpool"
)

// Catalogue is what the server needs of the catalogue: a way to ask for a run.
type Catalogue interface{ Kick() }

type Server struct {
	db        *pgxpool.Pool
	token     string
	catalogue Catalogue // nil when IGDB isn't configured
}

// An export is a few hundred KB; this leaves room for a library many times the size.
const maxExport = 64 << 20

func New(db *pgxpool.Pool, ingestToken string, catalogue Catalogue) http.Handler {
	s := &Server{db: db, token: ingestToken, catalogue: catalogue}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("POST /api/library", s.withToken(s.receiveLibrary))
	mux.HandleFunc("POST /api/catalogue/run", s.withToken(s.runCatalogue))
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
