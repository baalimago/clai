// Package exampleprofiles embeds the premade profiles clai installs into a
// new config dir. The JSON files are both examples and the seed source.
package exampleprofiles

import "embed"

// Premade holds the role profiles seeded into <config-dir>/profiles.
//
//go:embed orchestrate.json plan.json validate.json work.json review.json fix.json
var Premade embed.FS
