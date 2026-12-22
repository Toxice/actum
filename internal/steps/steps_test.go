package steps

import (
	"sort"
	"strings"
	"testing"
)

func TestStepTable(t *testing.T) {
	sorted := func(s string) string {
		f := strings.Fields(s)
		sort.Strings(f)
		return strings.Join(f, " ")
	}
	// design 5.4: the whole list
	want := map[Kind]string{
		Effect:   "GET HEAD OPTIONS DELETE POST PUT PATCH GRPC ASK TOOL RUN LLM READ WRITE KV SAVE NOW UUID LOG FAIL",
		Decision: "DENY CONFIRM REWRITE NOTE",
		Pure: "then tap as when check map filter find any all sort_by reverse first last take len sum min max unique append join range " +
			"get pick omit merge keys values or json text trim lower upper split contains starts_with ends_with matches replace",
		Option: "retry timeout auth header query raw catch limit system model max_tokens cwd stdin env proto",
	}
	for k, names := range want {
		if got := strings.Join(Names(k), " "); got != sorted(names) {
			t.Errorf("Names(%v)\n got %s\nwant %s", k, got, sorted(names))
		}
	}
	rows := []struct {
		name     string
		kind     Kind
		min, max int
		options  string
	}{
		{"GET", Effect, 1, 2, "retry timeout auth header query raw catch"},
		{"POST", Effect, 1, 3, "retry timeout auth header query raw catch"},
		{"ASK", Effect, 2, 2, "timeout auth raw catch"},
		{"LLM", Effect, 1, 1, "retry timeout system model max_tokens catch"},
		{"RUN", Effect, 1, 2, "retry timeout cwd stdin env catch"},
		{"KV", Effect, 1, 2, ""},
		{"SAVE", Effect, 1, 1, ""},
		{"map", Pure, 1, 1, "limit catch"},
		{"then", Pure, 1, 1, "catch"},
	}
	for _, r := range rows {
		s, ok := Lookup(r.name)
		if !ok || s.Kind != r.kind || s.Min != r.min || s.Max != r.max || strings.Join(s.Options, " ") != r.options {
			t.Errorf("Lookup(%q) = %+v, %v; want %+v", r.name, s, ok, r)
		}
	}
	if s, _ := Lookup("when"); s.Max != -1 || strings.Join(s.Named, " ") != "else" {
		t.Errorf("when: %+v", s)
	}
	if s, _ := Lookup("FAIL"); strings.Join(s.Named, " ") != "fix" {
		t.Errorf("FAIL: %+v", s)
	}
	for _, n := range Names(Effect, Decision, Pure, Option) {
		s, _ := Lookup(n)
		io := strings.Contains(" GET HEAD OPTIONS DELETE POST PUT PATCH GRPC ASK TOOL RUN LLM READ WRITE ", " "+n+" ")
		plain := strings.Contains(" GET HEAD OPTIONS LLM ", " "+n+" ")
		if s.IO != io || s.Plain != plain || s.HeadOnly != (n == "range") {
			t.Errorf("%s: IO=%v Plain=%v HeadOnly=%v", n, s.IO, s.Plain, s.HeadOnly)
		}
	}
	if _, ok := Lookup("add_note"); ok {
		t.Error("an action name is not in the table")
	}
}
