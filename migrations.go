// Package backend is the repository root of ITMO.Widgets Backend. Its only Go content is the Flyway migration
// scripts, embedded from the place the Kotlin build keeps them: go:embed cannot reach a parent directory, so the
// embedding package has to sit above src/.
package backend

import "embed"

// MigrationsDir is the directory of the versioned scripts inside [Migrations].
const MigrationsDir = "src/main/resources/db/migration"

// Migrations holds every V<n>__<description>.sql script, shared with the Kotlin image (docs/ops/database.md).
//
//go:embed src/main/resources/db/migration/*.sql
var Migrations embed.FS
