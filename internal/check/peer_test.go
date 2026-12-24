package check

import (
	"strings"
	"testing"
)

func TestAskTargetsAndMessages(t *testing.T) {
	for body, want := range map[string]string{
		`ASK("dana/planner/ask_calendar", "q")`:    "",
		`ASK("dana/planner/ask_calendar", {a: 1})`: "",
		`ASK("https://h.example", {a: 1})`:         "",
		`ASK("dana/x", "q")`:                       `write "name/agent/action"`,
		`ASK("agent.example.com", "q")`:            `write "name/agent/action"`,
		`ASK("dana/planner/ask_calendar", [1])`:    "pass a str or a record",
		`ASK("dana/planner/ask_calendar", 1)`:      "pass a str or a record",
	} {
		es := checkSrc(t, `script "t" { do { `+body+` } }`)
		if want == "" {
			if len(es) != 0 {
				t.Errorf("%s: %v", body, es)
			}
		} else if len(es) != 1 || !strings.HasPrefix(es[0].Fix, want) {
			t.Errorf("%s: %v", body, es)
		}
	}
}
