// Package migrations embeds the PostgreSQL migrations for the deployment binary.
package migrations

import "embed"

//go:embed *.sql
var SQL embed.FS
