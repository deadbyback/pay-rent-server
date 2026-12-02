// Package migrations embeds the goose SQL migrations into the binary.
//
// Rules: only additive changes (new tables, nullable or defaulted columns);
// a column is dropped two releases after the code stops using it.
package migrations

import "embed"

// FS holds every *.sql migration in this directory.
//
//go:embed *.sql
var FS embed.FS
