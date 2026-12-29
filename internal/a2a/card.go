package a2a

import "github.com/toxice/ostio-cli/internal/program"

// BuildCard is the card of a program with an a2a block: one skill, one of the block's actions (design 5.12).
// endpoint is the full address of the A2A endpoint.
func BuildCard(p *program.Program, action, endpoint string, needsToken bool) Card {
	block := p.Server.A2A
	skill := p.Actions[action]
	name, desc := p.Server.Name, p.Server.Desc
	if desc == "" {
		desc = skill.Desc
	}
	c := baseCard(name, desc, block.Version, endpoint, needsToken)
	c.Skills = []Skill{{ID: skill.Name, Name: skill.Name, Description: skill.Desc,
		Tags: append([]string{}, block.Tags...), Examples: block.Examples}} // tags is required, so [] and not null
	return c
}

// BareCard is for a caller who may not see what is at endpoint, or whether anything is: it says that a key is
// needed and nothing else.
func BareCard(name, endpoint string) Card {
	return baseCard(name, "A key is needed to use this agent.", "1.0.0", endpoint, true)
}

// baseCard is all of a card but the skills.
func baseCard(name, desc, version, url string, needsToken bool) Card {
	// one endpoint speaks both versions; a 1.x client takes the first entry, a 0.3 client the url
	c := Card{
		Name: name, Description: desc, Version: version,
		SupportedInterfaces: []Interface{{URL: url, ProtocolBinding: jsonrpc, ProtocolVersion: "1.0"}, {URL: url, ProtocolBinding: jsonrpc, ProtocolVersion: "0.3"}},
		URL:                 url, PreferredTransport: jsonrpc, AdditionalInterfaces: []AgentInterface{{URL: url, Transport: jsonrpc}}, ProtocolVersion: "0.3.0",
		DefaultInputModes:  []string{"text/plain", "application/json"},
		DefaultOutputModes: []string{"application/json", "text/plain"},
		Skills:             []Skill{},
	}
	if needsToken {
		c.SecuritySchemes = map[string]Scheme{"bearer": {HTTPAuth: &HTTPAuth{Scheme: "Bearer"}, Type: "http", Scheme: "Bearer"}}
		c.Security = []map[string][]string{{"bearer": {}}}
		c.SecurityRequirements = []SecurityRequirement{{Schemes: map[string]StringList{"bearer": {List: []string{}}}}}
	}
	return c
}
