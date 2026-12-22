package interp

import "testing"

// 2^53+1 has no float64, so an int and a float must be compared without rounding the int.
func TestIntAndFloatCompareExactly(t *testing.T) {
	const big, near = "9007199254740993", "9007199254740992.0"
	for expr, want := range map[string]string{
		big + " == " + near:                                           "false",
		near + " == " + big:                                           "false",
		big + " != " + near:                                           "true",
		big + " > " + near:                                            "true",
		near + " < " + big:                                            "true",
		"9007199254740992 == " + near:                                 "true",
		"9223372036854775807 == 9223372036854775808.0":                "false",
		"9223372036854775807 < 9223372036854775808.0":                 "true",
		"1152921504606846976 == 1152921504606846976.0":                "true",
		"[" + big + ", " + near + "].min()":                           "9007199254740992",
		"[" + near + ", " + big + "].max()":                           big,
		"[" + big + ", " + near + "].sort_by(_)":                      "[9007199254740992," + big + "]",
		"[" + big + "].contains(" + near + ")":                        "false",
		"[" + big + ", " + near + "].unique().len()":                  "2",
		"[9007199254740992, " + near + "].unique().len()":             "1",
		"[1152921504606846976, 1152921504606846976.0].unique().len()": "1",
		"0.0 * -1.0 == 0":                                             "true",
		"[0.0, 0.0 * -1.0, 0].unique().len()":                         "1",
		"[1, 1.0, 1.5].unique().len()":                                "2",
	} {
		rt := newRT(t, `action "t" { description = "d", output = any, do { then(`+expr+`) } }`, nil)
		if got := call(t, rt, "t", ""); got != want {
			t.Errorf("%s = %s, want %s", expr, got, want)
		}
	}
}
