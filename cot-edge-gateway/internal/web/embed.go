// Package web embeds the standalone diagnostic dashboard without external assets.
package web

import "embed"

//go:embed static/index.html
var Static embed.FS
