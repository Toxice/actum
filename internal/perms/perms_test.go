package perms

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
)

func TestPermsHost(t *testing.T) {
	s := FromAllows([]ast.Allow{{Kind: "net", Values: []string{"*.notion.com", "Example.org"}}}, t.TempDir())
	for h, want := range map[string]bool{
		"api.notion.com": true, "a.b.notion.com": true, "notion.com": false, "evilnotion.com": false,
		"example.org": true, "EXAMPLE.ORG": true, "x.example.org": false,
	} {
		if got := s.Host(h); got != want {
			t.Errorf("Host(%q) = %v, want %v", h, got, want)
		}
	}
}

func TestPermsPaths(t *testing.T) {
	base := t.TempDir()
	s := FromAllows([]ast.Allow{{Kind: "read", Values: []string{`.\data`}}, {Kind: "write", Values: []string{"./out"}}}, base)
	for p, want := range map[string]bool{
		"data/x.csv": true, "data\\x.csv": true, "./data": true, "data/../secret.txt": false,
		"../data/x.csv": false, "datax/y": false, "out/a.txt": true, // write implies read
		filepath.Join(base, "data", "z"): true, filepath.Dir(base): false,
	} {
		if got := s.CanRead(p); got != want {
			t.Errorf("CanRead(%q) = %v, want %v", p, got, want)
		}
	}
	for p, want := range map[string]bool{"out/a.txt": true, "data/x.csv": false, "out/../data/x": false} {
		if got := s.CanWrite(p); got != want {
			t.Errorf("CanWrite(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestPermsCmd(t *testing.T) {
	s := FromAllows([]ast.Allow{{Kind: "run", Values: []string{"python", "git", "tools/runner"}}}, t.TempDir())
	for c, want := range map[string]bool{
		"python": true, "git": true, "pythonx": false, "node": false,
		"tools/runner": true, "./tools/../tools/runner": true, `tools\runner`: true, // an allowed path
		"other/runner": false, "out/python.bat": false, "/usr/bin/python": false, `C:\Python\python`: false, // a path never matches a bare name
		"runner": false, // and a bare name never matches a path
	} {
		if got := s.Cmd(c); got != want {
			t.Errorf("Cmd(%q) = %v, want %v", c, got, want)
		}
	}
	if runtime.GOOS == "windows" && (!s.Cmd("python.exe") || !s.Cmd("GIT.EXE") || !s.Cmd("python.bat") || !s.Cmd("TOOLS/RUNNER")) {
		t.Error("on Windows a bare name ignores .exe/.bat and case, and paths ignore case")
	}
}

func TestPermsFlags(t *testing.T) {
	s := FromAllows([]ast.Allow{{Kind: "llm"}, {Kind: "store"}, {Kind: "mcp", Values: []string{"notes"}}}, "")
	if !s.LLM || !s.Store || len(s.MCP) != 1 {
		t.Errorf("flags not set: %+v", s)
	}
}
