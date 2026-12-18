// Package config reads the service's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"
)

type Config struct {
	ListenAddr  string
	DatabaseURL string
	// IngestToken is the bearer token the Playnite extension sends with every export.
	IngestToken string
	// IGDB app credentials (a Twitch application). Without them the service still receives
	// exports, but builds no catalogue.
	IGDBClientID     string
	IGDBClientSecret string
	// How often the catalogue runs on its own, besides after every export.
	CatalogueEvery time.Duration
}

// Load reads the configuration. The database URL can be given whole (DATABASE_URL) or, as on the
// homelab, built from the password alone: the role, the database and the host follow the
// one-role-one-database convention.
func Load() (Config, error) {
	c := Config{
		ListenAddr:       env("LISTEN_ADDR", ":8080"),
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		IngestToken:      os.Getenv("ACQUIRED_TASTE_INGEST_TOKEN"),
		IGDBClientID:     os.Getenv("IGDB_CLIENT_ID"),
		IGDBClientSecret: os.Getenv("IGDB_CLIENT_SECRET"),
	}
	if c.DatabaseURL == "" {
		pw := os.Getenv("ACQUIRED_TASTE_DB_PASSWORD")
		if pw == "" {
			return c, errors.New("set DATABASE_URL or ACQUIRED_TASTE_DB_PASSWORD")
		}
		u := url.URL{
			Scheme:   "postgres",
			User:     url.UserPassword("acquired_taste", pw),
			Host:     env("ACQUIRED_TASTE_DB_HOST", "postgres:5432"),
			Path:     "/acquired_taste",
			RawQuery: "sslmode=disable",
		}
		c.DatabaseURL = u.String()
	}
	if len(c.IngestToken) < 16 {
		return c, errors.New("ACQUIRED_TASTE_INGEST_TOKEN must be set (16 characters at least)")
	}
	every, err := time.ParseDuration(env("CATALOGUE_EVERY", "24h"))
	if err != nil {
		return c, fmt.Errorf("CATALOGUE_EVERY: %w", err)
	}
	c.CatalogueEvery = every
	return c, nil
}

func (c Config) HasIGDB() bool { return c.IGDBClientID != "" && c.IGDBClientSecret != "" }

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
