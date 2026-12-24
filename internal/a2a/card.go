package a2a

import "github.com/toxice/actum/internal/program"

// BuildCard is the card of a program with an a2a block: one skill, one of the block's actions (design 5.12).
// endpoint is the full address of the A2A endpoint.
func BuildCard(p *program.Program, action, endpoint string, needsToken bool) Card {
	block := p.Server.A2A
	skill := p.Actions[action]
	name, desc := p.Server.Name, p.Server.Desc
	if desc == "" {
		desc = skill.Desc
	}
	// one endpoint speaks both versions; a 1.x client takes the first entry, a 0.3 client the url
	url := endpoint
	c := Card{
		Name: name, Description: desc, Version: block.Version,
		SupportedInterfaces: []Interface{{URL: url, ProtocolBinding: jsonrpc, ProtocolVersion: "1.0"}, {URL: url, ProtocolBinding: jsonrpc, ProtocolVersion: "0.3"}},
		URL:                 url, PreferredTransport: jsonrpc, AdditionalInterfaces: []AgentInterface{{URL: url, Transport: jsonrpc}}, ProtocolVersion: "0.3.0",
		DefaultInputModes:  []string{"text/plain", "application/json"},
		DefaultOutputModes: []string{"application/json", "text/plain"},
		Skills: []Skill{{ID: skill.Name, Name: skill.Name, Description: skill.Desc,
			Tags: append([]string{}, block.Tags...), Examples: block.Examples}}, // tags is required, so [] and not null
	}
	if needsToken {
		c.SecuritySchemes = map[string]Scheme{"bearer": {HTTPAuth: &HTTPAuth{Scheme: "Bearer"}, Type: "http", Scheme: "Bearer"}}
		c.Security = []map[string][]string{{"bearer": {}}}
		c.SecurityRequirements = []SecurityRequirement{{Schemes: map[string]StringList{"bearer": {List: []string{}}}}}
	}
	return c
}
