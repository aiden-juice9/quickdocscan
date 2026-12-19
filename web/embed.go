// Package web enthält die Oberfläche.
package web

import "embed"

//go:embed index.html app.js window.js style.css
var Files embed.FS
