// Package web holds the screens: one spreadsheet-style page, no build step.
package web

import _ "embed"

//go:embed app.html
var Page []byte
