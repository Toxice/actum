package a2a

import (
	"strings"

	"github.com/toxice/actum/internal/program"
)

// BuildCard is the card of a program with an a2a block: one skill, the block's action (design 5.12).
func BuildCard(p *program.Program, baseURL string, needsToken bool) Card {
	block := p.Server.A2A
	action := p.Actions[block.Action]
	name, desc := p.Server.Name, p.Server.Desc
	if desc == "" {
		desc = action.Desc
	}
	c := Card{
		Name: name, Description: desc, Version: block.Version,
		SupportedInterfaces: []Interface{{URL: strings.TrimRight(baseURL, "/") + "/a2a", ProtocolBinding: jsonrpc, ProtocolVersion: "1.0"}},
		DefaultInputModes:   []string{"text/plain", "application/json"},
		DefaultOutputModes:  []string{"application/json", "text/plain"},
		Skills: []Skill{{ID: action.Name, Name: action.Name, Description: action.Desc,
			Tags: append([]string{}, block.Tags...), Examples: block.Examples}}, // tags is required, so [] and not null
	}
	if needsToken {
		c.SecuritySchemes = map[string]Scheme{"bearer": {HTTPAuth: &HTTPAuth{Scheme: "Bearer"}}}
		c.SecurityRequirements = []SecurityRequirement{{Schemes: map[string]StringList{"bearer": {List: []string{}}}}}
	}
	return c
}
