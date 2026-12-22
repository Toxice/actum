package types

import (
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/value"
)

func obj(kv ...any) *value.Object {
	o := value.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

var row = &Record{Fields: []Field{{Name: "name", T: Str}, {Name: "age", T: Int}}}

func TestValidateCoerce(t *testing.T) {
	got, err := Validate(Int, 2.0, "$")
	if err != nil || got != int64(2) {
		t.Fatalf("2.0 as int: %v %v", got, err)
	}
	got, err = Validate(Float, int64(3), "$")
	if err != nil || got != float64(3) {
		t.Fatalf("3 as float: %v %v", got, err)
	}
	if _, err = Validate(Int, 2.5, "$"); err == nil {
		t.Fatal("2.5 as int should fail")
	}
	_, err = Validate(&Record{Fields: []Field{{Name: "age", T: Int}}}, obj("age", "12"), "$")
	if err == nil || err.Code != "validation_error" {
		t.Fatalf("want validation_error, got %v", err)
	}
	if want := `$.age: expected int, got str "12"`; err.Message != want {
		t.Fatalf("message %q want %q", err.Message, want)
	}
	if err.Fix == "" {
		t.Fatal("empty Fix")
	}
}

func TestValidateNested(t *testing.T) {
	rows := []any{
		obj("name", "a", "age", int64(1)),
		obj("name", "b", "age", 2.0),
		obj("name", "c", "age", int64(3)),
		obj("name", "d", "age", "12"),
	}
	_, err := Validate(&List{Elem: row}, rows, "$")
	if err == nil || !strings.HasPrefix(err.Message, "$[3].age:") {
		t.Fatalf("got %v", err)
	}
	// a record field holding a list, as in the spec example $.rows[3].age
	outer := &Record{Fields: []Field{{Name: "rows", T: &List{Elem: row}}}}
	_, err = Validate(outer, obj("rows", rows), "$")
	if err == nil || !strings.HasPrefix(err.Message, "$.rows[3].age:") {
		t.Fatalf("got %v", err)
	}
	// good input comes back coerced and the input is not mutated
	out, err := Validate(&List{Elem: row}, rows[:2], "$")
	if err != nil {
		t.Fatal(err)
	}
	age, _ := out.([]any)[1].(*value.Object).Get("age")
	if age != int64(2) {
		t.Fatalf("age %v (%T)", age, age)
	}
	if orig, _ := rows[1].(*value.Object).Get("age"); orig != 2.0 {
		t.Fatal("input was mutated")
	}
}

func TestValidateExtraFieldsKept(t *testing.T) {
	in := obj("name", "x", "extra", []any{"y"}, "age", int64(4))
	out, err := Validate(row, in, "$")
	if err != nil {
		t.Fatal(err)
	}
	o := out.(*value.Object)
	if v, ok := o.Get("extra"); !ok || len(v.([]any)) != 1 {
		t.Fatal("extra field dropped")
	}
	if strings.Join(o.Keys, ",") != "name,extra,age" {
		t.Fatalf("key order %v", o.Keys)
	}
}

func TestValidateMissingField(t *testing.T) {
	_, err := Validate(row, obj("name", "x"), "$")
	if err == nil || !strings.Contains(err.Message, `"age"`) || !strings.HasPrefix(err.Message, "$:") {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Fix, "int?") {
		t.Fatalf("fix should offer the optional form: %q", err.Fix)
	}
	opt := &Record{Fields: []Field{{Name: "n", T: &Optional{Int}, Optional: true}}}
	out, err := Validate(opt, obj(), "$")
	if err != nil || len(out.(*value.Object).Keys) != 0 {
		t.Fatalf("optional missing: %v %v", out, err)
	}
}

func TestValidateOptionalEnum(t *testing.T) {
	if got, err := Validate(&Optional{Int}, nil, "$"); err != nil || got != nil {
		t.Fatalf("null for int?: %v %v", got, err)
	}
	if got, err := Validate(&Optional{Int}, 3.0, "$"); err != nil || got != int64(3) {
		t.Fatalf("3.0 for int?: %v %v", got, err)
	}
	if _, err := Validate(Int, nil, "$"); err == nil || !strings.Contains(err.Message, "got null") {
		t.Fatalf("null for int: %v", err)
	}
	e := &Enum{Values: []string{"a", "b"}}
	if _, err := Validate(e, "a", "$"); err != nil {
		t.Fatal(err)
	}
	_, err := Validate(e, "x", "$.k")
	if err == nil || err.Code != "validation_error" || !strings.Contains(err.Fix, "a, b") {
		t.Fatalf("got %v", err)
	}
}

func TestValidateScalarsAndMaps(t *testing.T) {
	bad := []struct {
		t Type
		v any
	}{
		{Str, int64(1)}, {Bool, "true"}, {Null, "x"}, {Duration, int64(5)}, {Secret, "plain"},
		{&List{Elem: Int}, "x"}, {&Map{Elem: Int}, []any{}}, {row, "x"},
	}
	for _, c := range bad {
		if _, err := Validate(c.t, c.v, "$"); err == nil || err.Code != "validation_error" || err.Fix == "" {
			t.Errorf("%s <- %#v: want validation_error with fix, got %v", c.t, c.v, err)
		}
	}
	if got, err := Validate(&Map{Elem: Int}, obj("a", 1.0), "$"); err != nil || got.(*value.Object).M["a"] != int64(1) {
		t.Fatalf("map<int>: %v %v", got, err)
	}
	_, err := Validate(&Map{Elem: Int}, obj("a", "z"), "$")
	if err == nil || !strings.HasPrefix(err.Message, "$.a:") {
		t.Fatalf("map path: %v", err)
	}
	if got, err := Validate(Any, obj("x", 1), "$"); err != nil || got == nil {
		t.Fatalf("any: %v %v", got, err)
	}
	if got, err := Validate(Duration, "90s", "$"); err != nil || got != 90*time.Second {
		t.Fatalf("duration string: %v %v", got, err)
	}
	s := value.NewSecret("K", "v")
	if got, err := Validate(Secret, s, "$"); err != nil || got != s {
		t.Fatalf("secret: %v %v", got, err)
	}
}

func TestValidateSecretNeverInMessage(t *testing.T) {
	_, err := Validate(Str, value.NewSecret("K", "hunter2"), "$")
	if err == nil || strings.Contains(err.Message+err.Fix, "hunter2") {
		t.Fatalf("got %v", err)
	}
}

func TestAssignable(t *testing.T) {
	rec := func(fs ...Field) *Record { return &Record{Fields: fs} }
	cases := []struct {
		from, to Type
		want     bool
	}{
		{Int, Int, true}, {Int, Float, true}, {Float, Int, false}, {Str, Int, false},
		{Any, Int, true}, {Int, Any, true}, {Any, Any, true},
		{Secret, Secret, true}, {Secret, Any, false}, {Secret, Str, false}, {Str, Secret, false}, {Any, Secret, true},
		{Null, &Optional{Int}, true}, {Int, &Optional{Int}, true}, {&Optional{Int}, Int, true}, {&Optional{Int}, Str, false},
		{&Optional{Int}, &Optional{Float}, true}, {Null, Int, false},
		{&List{Elem: Int}, &List{Elem: Float}, true}, {&List{Elem: Str}, &List{Elem: Int}, false},
		{&Map{Elem: Int}, &Map{Elem: Any}, true}, {&List{Elem: Int}, &Map{Elem: Int}, false},
		{&Enum{Values: []string{"a"}}, &Enum{Values: []string{"a", "b"}}, true},
		{&Enum{Values: []string{"a", "c"}}, &Enum{Values: []string{"a", "b"}}, false},
		{&Enum{Values: []string{"a"}}, Str, true}, {Str, &Enum{Values: []string{"a"}}, false},
		// extra fields on the source are fine; a missing required field is not
		{rec(Field{Name: "a", T: Int}, Field{Name: "b", T: Str}), rec(Field{Name: "a", T: Int}), true},
		{rec(Field{Name: "a", T: Int}), rec(Field{Name: "a", T: Int}, Field{Name: "b", T: Str}), false},
		{rec(Field{Name: "a", T: Int}), rec(Field{Name: "a", T: Int}, Field{Name: "b", T: &Optional{Str}, Optional: true}), true},
		{rec(Field{Name: "a", T: &Optional{Int}, Optional: true}), rec(Field{Name: "a", T: Int}), false},
		// a record literal and a map literal are both {...}, so a record fits a map when every field fits the element
		{rec(Field{Name: "a", T: Int}, Field{Name: "b", T: Float}), &Map{Elem: Float}, true},
		{rec(Field{Name: "a", T: Int}, Field{Name: "b", T: Str}), &Map{Elem: Int}, false},
		{rec(Field{Name: "a", T: Int}), &Map{Elem: Any}, true},
		{&Map{Elem: Int}, rec(Field{Name: "a", T: Int}), false},
		{&Func{Params: []Type{Int}, Ret: Int}, &Func{Params: []Type{Int}, Ret: Float}, true},
		{&Func{Params: []Type{Int}, Ret: Int}, &Func{Params: []Type{Int, Int}, Ret: Int}, false},
	}
	for _, c := range cases {
		if got := Assignable(c.from, c.to); got != c.want {
			t.Errorf("Assignable(%s, %s) = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestDurationRoundTrip(t *testing.T) {
	for _, d := range []time.Duration{30 * time.Second, 90 * time.Minute, 48 * time.Hour, 1500 * time.Millisecond, 0} {
		got, err := Validate(Duration, value.FormatDuration(d), "$")
		if err != nil || got != d {
			t.Fatalf("%v -> %q -> %v %v", d, value.FormatDuration(d), got, err)
		}
	}
}

func TestProject(t *testing.T) {
	v, err := value.Unmarshal([]byte(`{"a":{"b":1,"x":2},"l":[{"b":3,"x":4}],"m":{"k":{"b":5,"x":6}},"o":null,"free":{"x":7},"extra":8}`))
	if err != nil {
		t.Fatal(err)
	}
	in := &Record{Fields: []Field{{Name: "b", T: Int}}}
	typ := &Record{Fields: []Field{
		{Name: "o", T: &Optional{Inner: in}, Optional: true},
		{Name: "a", T: in}, {Name: "l", T: &List{Elem: in}}, {Name: "m", T: &Map{Elem: in}},
		{Name: "free", T: Any}, {Name: "absent", T: Str, Optional: true},
	}}
	got, merr := value.Marshal(Project(typ, v))
	if want := `{"a":{"b":1},"l":[{"b":3}],"m":{"k":{"b":5}},"o":null,"free":{"x":7}}`; merr != nil || string(got) != want {
		t.Errorf("got %s %v, want %s", got, merr, want)
	}
	if got, _ := value.Marshal(Project(Any, v)); !strings.Contains(string(got), "extra") {
		t.Errorf("any must keep all: %s", got)
	}
}
