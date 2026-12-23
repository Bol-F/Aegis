// Package migrations embeds the ordered schema migrations. A published file
// never changes: its checksum is stored when it is applied.
package migrations

import "embed"

// Files holds every numbered migration.
//
//go:embed *.sql
var Files embed.FS
