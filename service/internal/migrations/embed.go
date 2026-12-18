// Package migrations holds the database schema as goose migrations, embedded so the binary brings
// its own schema and applies it on start. The first two were written for a database that already
// existed (built by hand and by the old n8n receiver): they only create what's missing.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
