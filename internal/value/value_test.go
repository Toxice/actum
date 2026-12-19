package value

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestObjectOrder(t *testing.T) {
	o := NewObject()
	o.Set("b", int64(1))
	o.Set("a", int64(2))
	o.Set("b", int64(3)) // replacing keeps the original position
	inner := NewObject()
	inner.Set("z", "é")
	inner.Set("y", []any{true, nil})
	o.Set("n", inner)
	got, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"b":3,"a":2,"n":{"z":"é","y":[true,null]}}`
	if string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
	if v, ok := o.Get("a"); !ok || v != int64(2) {
		t.Fatalf("Get a = %v %v", v, ok)
	}
	if _, ok := o.Get("nope"); ok {
		t.Fatal("Get of a missing key reported ok")
	}
}

func TestSecretMarshal(t *testing.T) {
	s := NewSecret("API_KEY", "hunter2")
	o := NewObject()
	o.Set("k", s)
	got, _ := json.Marshal(o)
	if string(got) != `{"k":"***"}` {
		t.Fatalf("got %s", got)
	}
	for _, out := range []string{s.String(), fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s", s, s, s, s)} {
		if out == "" || strings.Contains(out, "hunter2") {
			t.Fatalf("secret leaked in %q", out)
		}
	}
	if s.Reveal() != "hunter2" {
		t.Fatal("Reveal lost the value")
	}
}
