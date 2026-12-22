package types

import "testing"

func TestNewUnion(t *testing.T) {
	for _, c := range []struct {
		in   []Type
		want string
	}{
		{[]Type{Int}, "int"},
		{[]Type{Int, Str, Int}, "int | str"},
		{[]Type{NewUnion(Int, Str), Str, Bool}, "int | str | bool"},
		{[]Type{Int, Never}, "int"},
		{[]Type{Never, Never}, "never"},
		{nil, "never"},
		{[]Type{Int, Any}, "any"},
		{[]Type{Int, Null}, "int?"},
		{[]Type{Null, &Optional{Inner: Int}, Int}, "int?"},
		{[]Type{Null}, "null"},
		{[]Type{Int, Str, Null}, "(int | str)?"},
	} {
		if got := NewUnion(c.in...).String(); got != c.want {
			t.Errorf("%v: got %s, want %s", c.in, got, c.want)
		}
	}
}

func TestAssignableUnionAndNever(t *testing.T) {
	num := NewUnion(Int, Float)
	for _, c := range []struct {
		from, to Type
		want     bool
	}{
		{num, Float, true},
		{num, Int, false},
		{NewUnion(Int, Str), Int, false},
		{Never, Int, true},
		{&List{Elem: Never}, &List{Elem: Str}, true},
		{Int, NewUnion(Int, Str), true},
		{Bool, NewUnion(Int, Str), false},
		{&Optional{Inner: num}, Float, true},
	} {
		if got := Assignable(c.from, c.to); got != c.want {
			t.Errorf("%s -> %s: got %v", c.from, c.to, got)
		}
	}
}
