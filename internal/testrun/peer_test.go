package testrun

import "testing"

func TestMockAskPeer(t *testing.T) {
	wantAll(t, `
script "ask" { do { ASK("dana/planner/ask_calendar", {day: "tue"}) } }
test "mocked by the whole target" {
  mock ASK "dana/planner/ask_calendar" = "free"
  expect ask() == "free"
}
test "unmocked" {
  expect ask() == "free"
}
`, map[string]string{"mocked by the whole target": "", "unmocked": "not_mocked"})
}

func TestUnmockedPeerNamesTheTarget(t *testing.T) {
	p := src(t, `script "ask" { do { ASK("dana/planner/ask_calendar", "q") } }
test "t" { expect ask() == "x" }`)
	e := Run(p).Results[0].Err
	if e == nil || e.Fix != `add: mock ASK "dana/planner/ask_calendar" = "..."` {
		t.Fatalf("%+v", e)
	}
}
