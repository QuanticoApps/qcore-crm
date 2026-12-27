// Package web holds the screens: one spreadsheet-style page, no build step.
package web

import _ "embed"

//go:embed app.html
var Page []byte

// Icon is the picture in the browser tab of every page the CRM serves.
//
//go:embed favicon.ico
var Icon []byte
