package interp

import "testing"

func TestMethods(t *testing.T) {
	rows := []struct{ src, want string }{
		// str
		{`return "Hello".len()`, `5`},
		{`return "Hello".lower()`, `"hello"`},
		{`return "Hello".upper()`, `"HELLO"`},
		{`return "  a b ".trim()`, `"a b"`},
		{`return "a,b,,c".split(",")`, `["a","b","","c"]`},
		{`return "שלום".split("")`, `["ש","ל","ו","ם"]`},
		{`return "hello".contains("ell")`, `true`},
		{`return "hello".starts_with("he")`, `true`},
		{`return "hello".ends_with("he")`, `false`},
		{`return "a-b-c".replace("-", "+")`, `"a+b+c"`},
		{`return "hello".slice(1, 3)`, `"el"`},
		{`return "hello".slice(2)`, `"llo"`},
		{`return "שלום".slice(1, 3)`, `"לו"`},
		{`return "hello".slice(3, 99)`, `"lo"`},
		{`return " 42 ".to_int()`, `42`},
		{`return "x".to_int()`, `!validation_error`},
		{`return "2.5".to_float()`, `2.5`},
		{`return "x".to_float()`, `!validation_error`},
		{`return "x".contains(1)`, `!type_error`},
		// list
		{`return [1, 2, 3].len()`, `3`},
		{`return [1, 2, 3].map((x) => x * x)`, `[1,4,9]`},
		{`return [1, 2, 3, 4].filter((x) => x % 2 == 0)`, `[2,4]`},
		{`return [1, 2, 3].filter((x) => x)`, `!type_error`},
		{`return [1, 2, 3].find((x) => x > 1)`, `2`},
		{`return [1, 2, 3].find((x) => x > 5)`, `null`},
		{`return [1, 2, 3].any((x) => x > 2)`, `true`},
		{`return [1, 2, 3].any((x) => x > 3)`, `false`},
		{`return [].any((x) => true)`, `false`},
		{`return [1, 2, 3].all((x) => x > 0)`, `true`},
		{`return [1, 2, 3].all((x) => x > 1)`, `false`},
		{`return [].all((x) => false)`, `true`},
		{`return [{n: "b", a: 1}, {n: "a", a: 1}, {n: "c", a: 0}].sort_by((x) => x.a).map((x) => x.n)`, `["c","b","a"]`}, // stable
		{`return ["b", "a"].sort_by((x) => x)`, `["a","b"]`},
		{`return [1, "a"].sort_by((x) => x)`, `!type_error`},
		{`return [1, 2, 3].reverse()`, `[3,2,1]`},
		{`return [1, 2, 3].first()`, `1`},
		{`return [1, 2, 3].last()`, `3`},
		{`return [].first()`, `null`},
		{`return [1, 2, 3, 4].slice(1, 3)`, `[2,3]`},
		{`return [1, 2, 3, 4].slice(2)`, `[3,4]`},
		{`return [1, "a", null, 2.5].join("-")`, `"1-a-null-2.5"`},
		{`return [1, 2].contains(2)`, `true`},
		{`return [{a: 1}].contains({a: 1})`, `true`},
		{`return [1, 2, 3].sum()`, `6`},
		{`return [1, 2.5].sum()`, `3.5`},
		{`return [].sum()`, `0`},
		{`return ["a"].sum()`, `!type_error`},
		{`return [1, 2, 1, 3, 2].unique()`, `[1,2,3]`},
		{`return [1, 2, 3, 4, 5].chunk(2)`, `[[1,2],[3,4],[5]]`},
		{`return [1, 2].chunk(0)`, `!type_error`},
		{`return [].chunk(3)`, `[]`},
		// map / record
		{`return {a: 1, b: 2}.keys()`, `["a","b"]`},
		{`return {a: 1, b: 2}.values()`, `[1,2]`},
		{`return {a: 1}.has("a")`, `true`},
		{`return {a: null}.has("a")`, `true`},
		{`return {a: 1}.has("b")`, `false`},
		{`return {a: 1}.get("a", 9)`, `1`},
		{`return {a: 1}.get("b", 9)`, `9`},
		{`return {a: 1}.get("b")`, `null`},
		{`return {a: 1, b: 2}.merge({b: 3, c: 4})`, `{"a":1,"b":3,"c":4}`},
		{`return {a: 1, b: 2}.without("a")`, `{"b":2}`},
		{`return {a: 1}.merge(1)`, `!type_error`},
		// any
		{`return [1, {a: "é"}].to_json()`, `"[1,{\"a\":\"é\"}]"`},
		{`return 30s.to_json()`, `"\"30s\""`},
		{`return "x".type_name()`, `"str"`},
		{`return {}.type_name()`, `"record"`},
		{`return null?.type_name()`, `null`},
		{`return (1.5).type_name()`, `"float"`},
		// chunk result is list<list>, usable as one
		{`return [1, 2, 3].chunk(2).map((c) => c.sum())`, `[3,3]`},
	}
	for _, r := range rows {
		got, err := body(t, r.src)
		if len(r.want) > 0 && r.want[0] == '!' {
			if err == nil || err.Code != r.want[1:] {
				t.Errorf("%s\n  want error %s, got %q %v", r.src, r.want[1:], got, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s\n  unexpected error %v", r.src, err)
		} else if got != r.want {
			t.Errorf("%s\n  got  %s\n  want %s", r.src, got, r.want)
		}
	}
}
