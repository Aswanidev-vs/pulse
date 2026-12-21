// Package web embeds the static vanilla HTML/CSS/JavaScript dashboard.
package web

import "embed"

// Files holds the complete frontend served by the Go binary.
//
//go:embed index.html favicon.svg css js
var Files embed.FS
