// Package prompts embeds the instructions shipped with the server.
package prompts

import _ "embed"

//go:embed ask.md
var Ask string
