// Package skills embeds the tq skill in the binary so `tq setup` installs it without the sources.
package skills

import "embed"

//go:embed */SKILL.md */references/*.md
var FS embed.FS
