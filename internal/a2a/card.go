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
	// one endpoint speaks both versions; a 1.x client takes the first entry, a 0.3 client the url
	url := strings.TrimRight(baseURL, "/") + "/a2a"
	c := Card{
		Name: name, Description: desc, Version: block.Version,
		SupportedInterfaces: []Interface{{URL: url, ProtocolBinding: jsonrpc, ProtocolVersion: "1.0"}, {URL: url, ProtocolBinding: jsonrpc, ProtocolVersion: "0.3"}},
		URL:                 url, PreferredTransport: jsonrpc, AdditionalInterfaces: []AgentInterface{{URL: url, Transport: jsonrpc}}, ProtocolVersion: "0.3.0",
		DefaultInputModes:  []string{"text/plain", "application/json"},
		DefaultOutputModes: []string{"application/json", "text/plain"},
		Skills: []Skill{{ID: action.Name, Name: action.Name, Description: action.Desc,
			Tags: append([]string{}, block.Tags...), Examples: block.Examples}}, // tags is required, so [] and not null
	}
	if needsToken {
		c.SecuritySchemes = map[string]Scheme{"bearer": {HTTPAuth: &HTTPAuth{Scheme: "Bearer"}, Type: "http", Scheme: "Bearer"}}
		c.Security = []map[string][]string{{"bearer": {}}}
		c.SecurityRequirements = []SecurityRequirement{{Schemes: map[string]StringList{"bearer": {List: []string{}}}}}
	}
	return c
}
