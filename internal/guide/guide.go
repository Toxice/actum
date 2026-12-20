// Package guide embeds the agent reference printed by `actum guide`.
package guide

import "embed"

//go:embed *.md
var files embed.FS

// Short is the 1,500-word agent guide. A build without guide.md gets a one-line fallback, never an error.
func Short() string {
	return read("guide.md", "The Actum guide is not bundled in this build. See docs/superpowers/specs/ in the source repository.")
}

// Full is the whole language reference.
func Full() string { return read("full.md", "The full Actum reference is not bundled in this build.") }

func read(name, fallback string) string {
	b, err := files.ReadFile(name)
	if err != nil {
		return fallback + "\n"
	}
	return string(b)
}
