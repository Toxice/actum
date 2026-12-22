package check

import "github.com/toxice/actum/internal/errs"

const leakFix = "keep the secret out of values: pass it only to auth:, to headers: or run's env: as a record written in place, to basic(), or to a fn param typed secret"

// leak reports a secret that would end up somewhere it can be read (spec 5.10). Since secret is a real type that
// follows let aliases, reassignment and fn params, this is the whole leak analysis: every place that takes a
// value calls val(), which calls leak() when it sees the secret type.
func (c *checker) leak(pos errs.Pos, how string) {
	c.add(pos, "secret_leak", "a secret would be "+how, leakFix)
}
