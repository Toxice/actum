package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
)

// TestArgsHelper prints the arguments a batch shim handed on to it.
func TestArgsHelper(t *testing.T) {
	if os.Getenv("OSTIO_HELPER_ARGS") == "" {
		return
	}
	b, _ := json.Marshal(os.Args[slices.Index(os.Args, "--")+1:])
	os.Stdout.WriteString("ARGS=" + string(b) + "\n")
	os.Exit(0)
}

// shim writes a batch file of the npm kind in a folder with a space in its name.
func shim(t *testing.T, name string) (dir, path string) {
	dir = filepath.Join(t.TempDir(), "with space")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, name)
	body := "@echo off\r\n\"" + os.Args[0] + "\" -test.run=TestArgsHelper -- %*\r\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func TestRunBatchRefusesShellCharacters(t *testing.T) {
	dir, bat := shim(t, "tool.bat")
	_, cmdFile := shim(t, "other.CMD")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := NewReal(t.TempDir(), nil)
	bad := []string{`"&echo INJ>pwned.txt&"`, `a&echo INJ>pwned.txt`, `a|echo`, `%USERNAME%`, `a<b`, `a>pwned.txt`, `a^b`, `a!b`, `x) else (echo INJ`, `(`, "a\r\necho INJ>pwned.txt", "a\nb", "a\x00b"}
	for _, prog := range []string{bat, cmdFile, "tool", "tool.bat", bat + ".", bat + " ", strings.TrimSuffix(bat, ".bat"), strings.ToUpper(bat), filepath.ToSlash(bat)} {
		for _, a := range bad {
			cwd := t.TempDir()
			r, err := h.Run(context.Background(), RunRequest{Cmd: prog, Args: []string{"ok", a}, Cwd: cwd, Env: map[string]string{"OSTIO_HELPER_ARGS": "1"}})
			e, _ := err.(*errs.Error)
			if e == nil || e.Code != "run_failed" || e.Retryable || !strings.Contains(e.Message, "character") || !strings.Contains(e.Fix, ".exe") {
				t.Fatalf("%q %q: r=%+v err=%#v", prog, a, r, err)
			}
			if _, err := os.Stat(filepath.Join(cwd, "pwned.txt")); err == nil {
				t.Fatalf("%q %q ran a command", prog, a)
			}
		}
	}
}

func TestRunBatchPassesOrdinaryArguments(t *testing.T) {
	dir, bat := shim(t, "tool.bat")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	want := []string{"a b", "", "plain", `C:\dir with space\`, `C:\dir\`, "a=b", "c;d,e", `k=v\`, "*?.txt", "שלום עולם", "tab\there", "--x", "it's"}
	for _, prog := range []string{bat, "tool"} {
		r, err := NewReal(t.TempDir(), nil).Run(context.Background(), RunRequest{Cmd: prog, Args: want, Env: map[string]string{"OSTIO_HELPER_ARGS": "1"}})
		if err != nil || r.Code != 0 {
			t.Fatalf("%s: r=%+v err=%v", prog, r, err)
		}
		_, line, _ := strings.Cut(string(r.Out), "ARGS=")
		var got []string
		if json.Unmarshal([]byte(line), &got) != nil || !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q (out %s%s)", prog, got, want, r.Out, r.Err)
		}
	}
}

// A program that is not a batch file takes these characters as plain text.
func TestRunExeKeepsShellCharacters(t *testing.T) {
	want := []string{`"&|<>^!()%PATH%`}
	r, err := NewReal(t.TempDir(), nil).Run(context.Background(), RunRequest{Cmd: os.Args[0], Args: append([]string{"-test.run=TestArgsHelper", "--"}, want...), Env: map[string]string{"OSTIO_HELPER_ARGS": "1"}})
	if err != nil || !strings.Contains(string(r.Out), "%PATH%") {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}
