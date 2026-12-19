// Package web holds the user interface.
package web

import "embed"

// Files holds the page and the language files. Every lang/<code>.json is
// one language (see internal/i18n).
//
//go:embed index.html app.js window.js style.css lang/*.json
var Files embed.FS
