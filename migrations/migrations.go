// Package migrations holds the Flyway migration scripts of ITMO.Widgets Backend, the only source of DDL
// (docs/ops/database.md). The binary embeds them; internal/platform/migrate applies them.
package migrations

import "embed"

// Dir is the directory of the versioned scripts inside [FS].
const Dir = "."

// FS holds every V<n>__<description>.sql script. A script is immutable once it has shipped: its checksum is in the
// flyway_schema_history of every database.
//
//go:embed *.sql
var FS embed.FS
