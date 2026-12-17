// Package herdrapp embeds the board mod in the binary so `tq setup` installs it without the sources.
package herdrapp

import "embed"

//go:embed tq-board/main.js tq-board/mod.json
var Mod embed.FS
