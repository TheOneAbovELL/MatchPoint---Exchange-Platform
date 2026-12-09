// Package migrations embeds the versioned SQL files.
package migrations

import "embed"

//go:embed *.up.sql
var Files embed.FS
