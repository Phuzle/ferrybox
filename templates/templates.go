// Package templates holds ferrybox's app templates: one folder each, with a
// compose.yaml (written as JSON, which docker compose reads as YAML) and a
// template.json. internal/apps/templates reads and checks them; README.md
// says how to write one.
package templates

import "embed"

// FS is every template folder, inside the binary.
//
//go:embed */compose.yaml */template.json
var FS embed.FS
