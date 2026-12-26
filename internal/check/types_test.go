package check

import (
	"strings"
	"testing"
)

const typesHdr = `secret KEY
setting SKU = "s"
mcp "gh" { stdio = "x" }
setting MAX = 3
type Item = {name: str, price: float}
type Task = {id: str}
type Repo = {stargazers_count: int}
script "f" { input { kind: "a" | "b" = "a", n: int = 1 }, do { input.n } }
script "find_task" { output = Task?, do { KV("t") } }
script "get_repo" { output = Repo, do { {stargazers_count: 1} } }
script "add_note" { output { id: str }, do { {id: "n1"} } }
`

// typed wraps a chain in an action with the given output type.
func typed(output, chain string) string {
	return typesHdr + `action "a" {
  description = "d"
  input {
    n:     int          "n"
    name:  str          "name"
    title: str          "title"
    owner: str          "owner"
    opt:   int?         "opt"
    items: list<Item>   "items"
  }
  output = ` + output + `
  do {
    ` + chain + `
  }
}
`
}

func TestTypeRules(t *testing.T) {
	runRules(t, []rule{
		{"wrong literal", typed("int", `"a"`), "type_error", "int"},
		{"when union", typed("int", `input.n.when(_ == 0, "none")`), "type_error", "int"},
		{"when else union", typed("int", `input.n.when(_ == 0, 1, else: "x")`), "type_error", "int"},
		{"plus", typed("int", `then(1 + "a")`), "type_error", "numbers"},
		{"and", typed("any", `true.or(false).then(_ and 1)`), "type_error", ".or("},
		{"or on str", typed("any", `then(input.name or "x")`), "type_error", ".or()"},
		{"not int", typed("any", `then(not input.n)`), "type_error", "bool"},
		{"compare", typed("any", `then(1 < "a")`), "type_error", "numbers"},
		{"input field", typed("any", `input.titel`), "unknown_name", "did you mean title"},
		{"input field short", typed("any", `input.z`), "unknown_name", "items"},
		{"record field", typed("any", `input.items.map(_.nmae)`), "unknown_name", "name"},
		{"field on int", typed("any", `input.n.as(x).then(x.y)`), "type_error", "field"},
		{"field typo after step", typed("any", `get_repo().stargazer_count`), "unknown_name", "stargazers_count"},
		{"field on primitive after step", typed("any", `add_note().id.foo`), "type_error", "field"},
		{"let wrong output type", typed("int", "let s = \"hi\"\ns"), "type_error", "int"},
		{"str step on int", typed("any", `input.n.trim()`), "type_error", "str"},
		{"list step on str", typed("any", `input.name.map(_)`), "type_error", "list"},
		{"record step on list", typed("any", `input.items.pick("a")`), "type_error", "record"},
		{"len of int", typed("any", `input.n.len()`), "type_error", "list"},
		{"enum argument", typed("any", `f(kind: "bad")`), "type_error", `"a"`},
		{"argument type", typed("any", `f(n: input.name)`), "type_error", "int"},
		{"list item", typed("list<int>", `[1, "a"]`), "type_error", "int"},
		{"append", typed("list<int>", `[1].append("a")`), "type_error", "int"},
		{"missing output field", typed("{id: str}", `{name: "x"}`), "type_error", "id"},
		{"map result", typed("list<int>", `input.items.map(_.name)`), "type_error", "int"},
		{"check result", typed("int", `input.n.check(str)`), "type_error", "int"},
		{"setting type", typed("int", `SKU`), "type_error", "int"},
		{"len result", typed("str", `input.items.len()`), "type_error", "str"},
		{"catch result", typed("int", `LOG("x").then(1).catch("x_y", "s")`), "type_error", "int"},
		{"then result", typed("int", `then("s")`), "type_error", "int"},
		{"test argument", typesHdr + `test "t" { expect f(kind: "bad") == 1 }`, "type_error", `"a"`},
		{"schedule value", typesHdr + `action "s" { description = "d", input { n: int "n" }, output = int, do { input.n } }` + "\n" + `schedule "x" { every = 1m, action = s, with = {n: "1"} }`, "type_error", "int"},
		{"auth not a secret", typed("any", `GET("https://x/").auth(input.name)`), "type_error", "secret"},
		{"auth literal", typed("any", `GET("https://x/").auth("token")`), "type_error", "secret"},
	})
}

func TestShadowedValue(t *testing.T) {
	es := checkSrc(t, typed("any", `input.items.map(_.owner)`))
	e := find(es, "shadowed_value")
	if len(hard(es)) != 0 || e == nil || !e.Warning || !strings.Contains(e.Fix, ".as(") {
		t.Fatalf("got %v", es)
	}
}

func TestGradualAny(t *testing.T) {
	for _, chain := range []string{
		`GET("https://x.com/")`,
		`GET("https://x.com/").as(r).then(r.whatever.deep + 1)`,
		`GET("https://x.com/").get("x").map(_.a).first().then(_.b + 1).then(_ and true).then(1)`,
		`KV("k").append(1).sum()`,
		`input.opt`,
		`input.opt.then(_ + 1)`,
		`input.items.first().then(_.price).then(1).or(2)`,
	} {
		if es := checkSrc(t, typed("int", chain)); len(hard(es)) != 0 {
			t.Errorf("%s: %v", chain, es)
		}
	}
}

func TestNoFalsePositives(t *testing.T) {
	for _, c := range []struct{ output, chain string }{
		{"float", `then(0 + 1.5)`},
		{"float", `input.n.when(_ == 0, 1.5)`},
		{"int", `[{n: 1}].map(_.n).sum()`},
		{"int", `input.n.when(_ == 0, FAIL("zero", "z"))`},
		{"int", `input.n.when(_ == 0, null)`},
		{"any", `RUN("python", ["a"]).json()`},
		{"list<str>", `LLM("x").check(list<str>)`},
		{"any", `TOOL("gh/create_issue", {})`},
		{"Task", `find_task().then(_.id).then({id: _})`},
		{"str", `find_task().as(task).then(task.id)`},
		{"str", `find_task().id`},
		{"str", `add_note().id`},
		{"int", `get_repo().stargazers_count`},
		{"str", `LLM("x").check(Task).id`},
		{"str", `(input.n + 1).text()`},
		{"int", "let x = input.n + 1\nlet y = x * 2\ny"},
		{"str", "let r = LLM(\"x\").check(Task)\nr.id"},
		{`"x" | "y"`, `input.n.when(_ == 1, "x", else: "y")`},
		{"{name: str}", `input.items.first()`},
		{"map<int>", `{a: 1, b: 2}`},
		{"list<str>", `[]`},
		{"{a: int}", `{a: input.opt.or(0)}`},
		{"str", `[input.name, "b"].join(",")`},
		{"any", `[1].append("a")`},
		{"any", `then(input.items + [])`},
		{"bool", `input.name.contains("a").then(_ and not input.items.any(_.price > 1))`},
		{"int", `range(3).map(_ * 2).max()`},
		{"int", `input.n.or(0)`},
		{"int", `MAX`},
	} {
		if es := checkSrc(t, typed(c.output, c.chain)); len(hard(es)) != 0 {
			t.Errorf("%s %s: %v", c.output, c.chain, es)
		}
	}
	// wrong values are what a failing call is tested with
	src := typesHdr + `test "t" { expect f(kind: "bad", n: "x") fails "validation_error", expect f(kind: "bad") fails "other_code" }`
	if es := hard(checkSrc(t, src)); len(es) != 0 {
		t.Errorf("%v", es)
	}
}
