package perms

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/toxice/actum/internal/ast"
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
	s := FromAllows([]ast.Allow{{Kind: "run", Values: []string{"python", "git"}}}, t.TempDir())
	if !s.Cmd("python") || !s.Cmd("/usr/bin/python") || !s.Cmd(`C:\Python\python`) || s.Cmd("pythonx") || s.Cmd("node") {
		t.Error("plain program names do not match as expected")
	}
	if runtime.GOOS == "windows" && (!s.Cmd("python.exe") || !s.Cmd("GIT.EXE")) {
		t.Error("python.exe must match python on Windows")
	}
}

func TestPermsFlags(t *testing.T) {
	s := FromAllows([]ast.Allow{{Kind: "llm"}, {Kind: "store"}, {Kind: "mcp", Values: []string{"notes"}}}, "")
	if !s.LLM || !s.Store || len(s.MCP) != 1 {
		t.Errorf("flags not set: %+v", s)
	}
}
