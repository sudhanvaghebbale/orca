// Package web embeds Orca's HTML templates and static assets so the binary is self-contained.
package web

import "embed"

// FS holds the templates/ and static/ directories.
//
//go:embed templates static
var FS embed.FS
