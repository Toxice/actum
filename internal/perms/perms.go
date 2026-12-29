// Package perms holds the allow set of an action or script and answers "may this call happen?" (spec 5.5).
package perms

import (
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
)

// Set is what one action (or script) may do. Read and Write hold absolute, cleaned folders.
type Set struct {
	Net, Run, Read, Write, MCP []string
	ReadFiles, WriteFiles      []string // single files, absolute and cleaned
	Peer                       []string // connections whose agents it may ask
	LLM, Store                 bool
	Base                       string // folder relative paths resolve against: the folder of the .act file
}

// FromAllows builds a Set from allow clauses. Relative folders are relative to baseDir.
func FromAllows(allows []ast.Allow, baseDir string) Set {
	s := Set{Base: baseDir}
	for _, a := range allows {
		switch a.Kind {
		case "net":
			s.Net = append(s.Net, a.Values...)
		case "run":
			s.Run = append(s.Run, a.Values...)
		case "mcp":
			s.MCP = append(s.MCP, a.Values...)
		case "read":
			for _, v := range a.Values {
				s.Read = append(s.Read, s.Abs(v))
			}
		case "write":
			for _, v := range a.Values {
				s.Write = append(s.Write, s.Abs(v))
			}
		case "peer":
			s.Peer = append(s.Peer, a.Values...)
		case "llm":
			s.LLM = true
		case "store":
			s.Store = true
		}
	}
	return s
}

// Abs turns a path written in Ostio source (`/` or `\`) into a cleaned absolute path under Base.
func (s Set) Abs(p string) string {
	n := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(p, `\`, "/")))
	if !filepath.IsAbs(n) {
		if s.Base != "" {
			n = filepath.Join(s.Base, n)
		} else if a, err := filepath.Abs(n); err == nil {
			n = a
		}
	}
	return filepath.Clean(n)
}

// Host reports whether a call to host (no port) is allowed. `*.x.com` matches subdomains, not x.com.
func (s Set) Host(host string) bool {
	host = strings.ToLower(host)
	for _, p := range s.Net {
		p = strings.ToLower(p)
		if strings.HasPrefix(p, "*.") {
			if strings.HasSuffix(host, p[1:]) && len(host) > len(p)-1 {
				return true
			}
		} else if p == host {
			return true
		}
	}
	return false
}

// MayAsk reports whether the agents of the connection name may be asked.
func (s Set) MayAsk(name string) bool { return slices.Contains(s.Peer, name) }

// Cmd reports whether running this program is allowed. A bare name (no separator) is looked up on PATH and
// matches a bare allow value; on Windows its extension (.exe .cmd .bat .com) and case are ignored. A command with
// a path must equal an allow value that is also a path (after Abs), so a script cannot run a file it wrote.
func (s Set) Cmd(name string) bool {
	byPath := strings.ContainsAny(name, `/\`)
	for _, p := range s.Run {
		if strings.ContainsAny(p, `/\`) != byPath {
			continue
		}
		if byPath {
			if rel, err := filepath.Rel(s.Abs(p), s.Abs(name)); err == nil && rel == "." {
				return true
			}
		} else if progName(p) == progName(name) {
			return true
		}
	}
	return false
}

// ProgName is how a command name is compared: lower-case without .exe-like endings on Windows.
func ProgName(b string) string { return progName(b) }

func progName(b string) string {
	if runtime.GOOS == "windows" {
		b = strings.ToLower(b)
		switch path.Ext(b) {
		case ".exe", ".cmd", ".bat", ".com":
			b = strings.TrimSuffix(b, path.Ext(b))
		}
	}
	return b
}

// CanRead reports whether p is inside a readable or writable folder. `..` escapes are refused because the
// path is cleaned before it is compared.
func (s Set) CanRead(p string) bool {
	a := s.Abs(p)
	return inside(a, s.Read) || inside(a, s.Write) || is(a, s.ReadFiles) || is(a, s.WriteFiles)
}

func (s Set) CanWrite(p string) bool {
	a := s.Abs(p)
	return inside(a, s.Write) || is(a, s.WriteFiles)
}

// is reports that p is one of the files. Rel ignores case on Windows.
func is(p string, files []string) bool {
	for _, f := range files {
		if rel, err := filepath.Rel(f, p); err == nil && rel == "." {
			return true
		}
	}
	return false
}

func inside(p string, dirs []string) bool {
	for _, d := range dirs {
		if rel, err := filepath.Rel(d, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
