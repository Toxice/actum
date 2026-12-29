package hook

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/program"
)

// Targets lists all supported `--target` values for `ostio hooks print`.
var Targets = []string{"claude-code", "gemini-cli", "codex", "cursor", "antigravity"}

// SnippetFor builds the hook configuration snippet and user paste instructions for target.
func SnippetFor(target string, p *program.Program, exe, file string) ([]byte, string, error) {
	switch target {
	case "claude-code":
		note := `Paste "hooks" into your Claude Code settings.json. "onFailure": "block" needs Claude Code v2.1.295 or later.` + "\n" +
			`Warning: Claude Code skips hooks under --bare, and non-interactive -p runs cannot prompt on CONFIRM/ask hooks.`
		return Snippet(p, exe, file), note, nil
	case "gemini-cli":
		return geminiSnippet(p, exe, file), `Paste "hooks" into ~/.gemini/settings.json (or .gemini/settings.json).`, nil
	case "codex":
		return codexSnippet(p, exe, file), `Paste "hooks" into your Codex CLI hooks.json.`, nil
	case "cursor":
		return cursorSnippet(p, exe, file), `Paste into ~/.cursor/hooks.json (or .cursor/hooks.json).`, nil
	case "antigravity":
		return antigravitySnippet(p, exe, file), `Paste into your Antigravity plugin hooks.json and open /plugin to review the hooks.`, nil
	default:
		return nil, "", fmt.Errorf("unknown target %q; choose one of: %s", target, strings.Join(Targets, ", "))
	}
}

func quoteArg(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\"'\\") {
		escaped := strings.ReplaceAll(s, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return s
}

func shellCommand(exe, file, name string) string {
	return quoteArg(exe) + " hook " + quoteArg(file) + " " + quoteArg(name)
}

func matcherPattern(m string) string {
	if !simple.MatchString(m) {
		return "^(?:" + m + ")$"
	}
	return m
}

func encodeIndented(v any) []byte {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return []byte(b.String())
}

func geminiSnippet(p *program.Program, exe, file string) []byte {
	evMap := map[string]string{"before_tool": "BeforeTool", "after_tool": "AfterTool", "stop": "AfterAgent"}
	type cmdHandler struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type geminiEntry struct {
		Matcher string       `json:"matcher,omitempty"`
		Hooks   []cmdHandler `json:"hooks"`
	}
	byEvent := map[string][]geminiEntry{}
	for _, a := range p.Entry.Actions {
		ev := evMap[a.On]
		if a.Kind != "hook" || ev == "" {
			continue
		}
		h := cmdHandler{
			Type:    "command",
			Command: shellCommand(exe, file, a.Name),
			Timeout: int((p.Limit(a) + grace + 30*time.Second) / time.Millisecond),
		}
		byEvent[ev] = append(byEvent[ev], geminiEntry{Matcher: matcherPattern(a.Match), Hooks: []cmdHandler{h}})
	}
	return encodeIndented(map[string]any{"hooks": byEvent})
}

func codexSnippet(p *program.Program, exe, file string) []byte {
	type cmdHandler struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type codexEntry struct {
		Matcher string       `json:"matcher,omitempty"`
		Hooks   []cmdHandler `json:"hooks"`
	}
	byEvent := map[string][]codexEntry{}
	for _, a := range p.Entry.Actions {
		ev := events[a.On]
		if a.Kind != "hook" || ev == "" {
			continue
		}
		h := cmdHandler{
			Type:    "command",
			Command: shellCommand(exe, file, a.Name),
			Timeout: int((p.Limit(a) + grace + 30*time.Second) / time.Second),
		}
		byEvent[ev] = append(byEvent[ev], codexEntry{Matcher: matcherPattern(a.Match), Hooks: []cmdHandler{h}})
	}
	return encodeIndented(map[string]any{"hooks": byEvent})
}

func cursorSnippet(p *program.Program, exe, file string) []byte {
	evMap := map[string]string{"before_tool": "preToolUse", "after_tool": "postToolUse", "stop": "stop"}
	type cursorEntry struct {
		Matcher string `json:"matcher,omitempty"`
		Command string `json:"command"`
	}
	byEvent := map[string][]cursorEntry{}
	for _, a := range p.Entry.Actions {
		ev := evMap[a.On]
		if a.Kind != "hook" || ev == "" {
			continue
		}
		byEvent[ev] = append(byEvent[ev], cursorEntry{
			Matcher: matcherPattern(a.Match),
			Command: shellCommand(exe, file, a.Name),
		})
	}
	return encodeIndented(map[string]any{"version": 1, "hooks": byEvent})
}

func antigravitySnippet(p *program.Program, exe, file string) []byte {
	type agyHandler struct {
		Type    string `json:"type"`
		Matcher string `json:"matcher,omitempty"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	byEvent := map[string][]agyHandler{}
	for _, a := range p.Entry.Actions {
		ev := events[a.On]
		if a.Kind != "hook" || ev == "" {
			continue
		}
		byEvent[ev] = append(byEvent[ev], agyHandler{
			Type:    "command",
			Matcher: matcherPattern(a.Match),
			Command: shellCommand(exe, file, a.Name),
			Timeout: int((p.Limit(a) + grace + 30*time.Second) / time.Second),
		})
	}
	return encodeIndented(map[string]any{"ostio": byEvent})
}
