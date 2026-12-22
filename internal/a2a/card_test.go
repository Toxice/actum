package a2a

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/program"
)

func TestBuildCard(t *testing.T) {
	p, errList := program.Load("../../examples/triage_agent.act")
	if len(errList) > 0 {
		t.Fatal(errList[0])
	}
	b, _ := json.Marshal(BuildCard(p, "https://h.example", true))
	want := `{"name":"triage_agent","description":"Sorts support messages into a queue and an urgency",` +
		`"supportedInterfaces":[{"url":"https://h.example/a2a","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],"version":"1.0.0",` +
		`"capabilities":{"streaming":false},"securitySchemes":{"bearer":{"httpAuthSecurityScheme":{"scheme":"Bearer"}}},` +
		`"securityRequirements":[{"schemes":{"bearer":{"list":[]}}}],"defaultInputModes":["text/plain","application/json"],` +
		`"defaultOutputModes":["application/json","text/plain"],"skills":[{"id":"triage","name":"triage",` +
		`"description":"Decide which support queue a message belongs to and whether it is urgent.","tags":[],` +
		`"examples":["My card was charged twice","How do I export my data?"]}]}`
	if string(b) != want {
		t.Errorf("card:\n got %s\nwant %s", b, want)
	}
	if b, _ := json.Marshal(BuildCard(p, "http://h", false)); strings.Contains(string(b), "securit") {
		t.Errorf("no token, but a security scheme: %s", b)
	}
}
