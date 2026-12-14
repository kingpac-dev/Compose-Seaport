package web

import "embed"

// DistFS embeds the compiled React SPA assets from web/dist.
//
//go:embed all:dist
var DistFS embed.FS
