// Package web embeds the HTML templates and static assets into the server binary.
package web

import "embed"

//go:embed templates static
var FS embed.FS
