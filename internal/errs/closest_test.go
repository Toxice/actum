package errs

import "testing"

func TestClosest(t *testing.T) {
	if got := Closest("titel", []string{"body", "title"}); got != "title" {
		t.Fatal(got)
	}
	if got := Closest("abcdef", []string{"title"}); got != "" {
		t.Fatal(got)
	}
	if got := Closest("é", []string{"e"}); got != "e" { // distance counts runes
		t.Fatal(got)
	}
}
