package migrations

import "embed"

// FS embeds all ordered PostgreSQL schema migration files (001_*.sql .. 00N_*.sql).
//
//go:embed *.sql
var FS embed.FS
