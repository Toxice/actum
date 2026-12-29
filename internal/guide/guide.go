// Package guide embeds the agent reference printed by `ostio guide`.
package guide

import "embed"

//go:embed *.md
var files embed.FS

// Short is the 1,500-word agent guide. A build without guide.md gets a one-line fallback, never an error.
func Short() string {
	return read("guide.md", "The Ostio guide is not bundled in this build. See docs/ostio.md in the source repository.")
}

// Full is the whole language reference.
func Full() string { return read("full.md", "The full Ostio reference is not bundled in this build.") }

// Agents is the guide for programs that offer actions to other agents, or ask them (`ostio guide --agents`).
func Agents() string {
	return read("agents.md", "The agents' guide is not bundled in this build. See docs/ostio.md in the source repository.")
}

func read(name, fallback string) string {
	b, err := files.ReadFile(name)
	if err != nil {
		return fallback + "\n"
	}
	return string(b)
}
