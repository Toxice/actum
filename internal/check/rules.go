package check

import (
	"os"
	"path/filepath"
	"regexp"

	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/types"
)

var (
	snakeRe  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	pascalRe = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	upperRe  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
)

// rules checks the declarations: naming, descriptions, server files, webhooks, secrets (spec 5.4, 5.14, 6).
func (c *checker) rules() {
	p := c.p
	for _, f := range p.Files {
		for _, t := range f.Types {
			if !pascalRe.MatchString(t.Name) {
				c.add(t.Pos, "bad_name", "type name "+t.Name+" is not PascalCase", "use PascalCase, for example "+pascalize(t.Name))
			}
		}
		for _, s := range f.Secrets {
			if !upperRe.MatchString(s.Name) {
				c.add(s.Pos, "bad_name", "secret name "+s.Name+" is not UPPER_CASE", "use UPPER_CASE, for example "+upperize(s.Name))
			}
		}
		for _, m := range f.MCPs {
			if m.Auth != "" && !p.Secrets[m.Auth] {
				c.unknownSecret(m.Pos, m.Auth)
			}
		}
	}
	if e := p.Entry; e != nil && e.Server != nil {
		const fix = "move this into an action or fn: a file with a server line may only declare things"
		for _, a := range e.Allows {
			c.add(a.Pos, "server_statements", "a server file cannot have a top-level allow", fix)
		}
		for _, s := range e.Stmts {
			c.add(s.P(), "server_statements", "a server file cannot have top-level statements", fix)
		}
	}
	for _, w := range p.Webhooks {
		switch {
		case w.Token == "":
			c.add(w.Pos, "webhook_token", "webhook "+w.Path+" has no token", "add token SECRET_NAME after the action, for example: webhook \""+w.Path+"\" do "+w.Action+" token HOOK_TOKEN")
		case !p.Secrets[w.Token]:
			c.unknownSecret(w.Pos, w.Token)
		}
		if _, ok := p.Actions[w.Action]; !ok {
			c.add(w.Pos, "webhook_unknown_action", "webhook "+w.Path+" calls "+w.Action+", which is not an action", didYouMean(w.Action, keysOf(p.Actions), "actions"))
		}
	}
	c.missingSecrets()
}

func (c *checker) unknownSecret(pos errs.Pos, name string) {
	c.add(pos, "unknown_secret", "the secret "+name+" is not declared", "declare it with: secret "+name)
}

// missingSecrets warns about a declared secret that is in neither the environment nor .env (spec 5.10).
func (c *checker) missingSecrets() {
	dot, _ := host.LoadDotEnv(filepath.Join(c.p.Dir, ".env"))
	done := map[string]bool{}
	for _, f := range c.p.Files {
		for _, s := range f.Secrets {
			if done[s.Name] {
				continue
			}
			done[s.Name] = true
			if _, ok := os.LookupEnv(s.Name); ok {
				continue
			}
			if _, ok := dot[s.Name]; ok {
				continue
			}
			c.warn(s.Pos, "missing_secret", "the secret "+s.Name+" is not set", "set "+s.Name+" in the environment or in .env next to "+filepath.Base(c.p.Entry.Path))
		}
	}
}

func (c *checker) actionRules(a *ast.Action, s *sig) {
	if a.Desc == "" {
		c.add(a.Pos, "missing_description", "action "+a.Name+" has no description", `add a quoted description line after the signature: "What this action does."`)
	}
	if !snakeRe.MatchString(a.Name) {
		c.add(a.Pos, "bad_name", "action name "+a.Name+" is not snake_case", "use snake_case, for example "+snakeize(a.Name))
	}
	for i, p := range a.Params {
		if !snakeRe.MatchString(p.Name) {
			c.add(p.Pos, "bad_name", "param name "+p.Name+" is not snake_case", "use snake_case, for example "+snakeize(p.Name))
		}
		if s.types[i] == types.Secret {
			c.add(p.Pos, "secret_leak", "action param "+p.Name+" has type secret, so it would appear in the tool schema", "declare the secret with `secret NAME` and use it inside the action, or take a secret in a fn param")
		}
	}
}

func (c *checker) failStmt(n *ast.Fail, sc *scope) {
	code, lit := litStr(n.Code)
	switch {
	case !lit:
		c.add(n.Code.P(), "bad_name", "the code of fail must be a plain string, not computed", `write the snake_case code in place: fail("not_found", "message", fix: "...")`)
	case !snakeRe.MatchString(code):
		c.add(n.Code.P(), "bad_name", "the fail code "+code+" is not snake_case", "use lowercase words joined by _, for example "+snakeize(code))
	}
	if !lit {
		c.val(n.Code, sc, "used as an error code")
	}
	c.val(n.Msg, sc, "put in an error message")
	if n.Fix != nil {
		c.val(n.Fix, sc, "put in an error message")
	}
}

func snakeize(s string) string {
	var out []rune
	for i, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			if i > 0 && out[len(out)-1] != '_' {
				out = append(out, '_')
			}
			out = append(out, r+32)
		case r == '-' || r == ' ':
			out = append(out, '_')
		default:
			out = append(out, r)
		}
	}
	return string(out)
}

func pascalize(s string) string {
	up, out := true, []rune{}
	for _, r := range s {
		if r == '_' || r == '-' {
			up = true
			continue
		}
		if up && r >= 'a' && r <= 'z' {
			r -= 32
		}
		up = false
		out = append(out, r)
	}
	return string(out)
}

func upperize(s string) string {
	out := []rune(snakeize(s))
	for i, r := range out {
		if r >= 'a' && r <= 'z' {
			out[i] = r - 32
		}
	}
	return string(out)
}
