// Package web embeds the built UI (web/dist, produced by `npm run build`).
package web

import "embed"

// Dist holds the built UI. It contains only .keep until the UI is built.
//
//go:embed all:dist
var Dist embed.FS
