package host

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/toxice/ostio-cli/internal/errs"
)

// shellChars mean something to cmd.exe. ( and ) are among them: in a batch file's own if or for block,
// "x) else (command" runs the command.
const shellChars = "\"%&|<>^!()\r\n\x00"

// prepare fixes which file cmd starts, and when that is a batch file, which only cmd.exe can run, refuses
// arguments cmd.exe would read as code and writes the command line itself.
func prepare(cmd *exec.Cmd, name string) error {
	if cmd.Err != nil {
		return nil // Run reports it
	}
	p := cmd.Path
	if !filepath.IsAbs(p) && cmd.Dir != "" {
		p = filepath.Join(cmd.Dir, p)
	}
	full, err := filepath.Abs(p)
	if err == nil {
		full, err = exec.LookPath(full) // adds the PATHEXT ending that Start would add
	}
	if err != nil {
		return errs.New("run_failed", "cannot start "+name+": "+err.Error(), "check that the program is installed and on PATH")
	}
	cmd.Path = full // Start runs the very file that is checked here
	if !isBatch(full) {
		return nil
	}
	refuse := func(where string, c byte) error {
		return errs.New("run_failed", fmt.Sprintf("%s is a batch file, run by cmd.exe, and %s holds the character %q, which cmd.exe reads as code", name, where, string(c)),
			`call the real .exe instead, for example RUN("node", ["C:/path/to/script.js"]), or pass the text with stdin(...)`)
	}
	if strings.Contains(full, "%") {
		return refuse("its path", '%')
	}
	var line strings.Builder
	line.WriteString(`""` + full + `"`)
	for i, a := range cmd.Args[1:] {
		if j := strings.IndexAny(a, shellChars); j >= 0 {
			return refuse(fmt.Sprintf("argument %d", i+1), a[j])
		}
		line.WriteByte(' ')
		if a != "" && !strings.ContainsAny(a, " \t;,=") {
			line.WriteString(a)
			continue
		}
		// trailing backslashes are doubled so that the program behind the batch file keeps the closing quote
		line.WriteString(`"` + a + a[len(strings.TrimRight(a, `\`)):] + `"`)
	}
	line.WriteByte('"') // /c drops this pair of outer quotes and keeps the ones inside
	sys := os.Getenv("SystemRoot")
	if sys == "" {
		return errs.New("run_failed", "cannot start "+name+": SystemRoot is not set", "set SystemRoot to the Windows folder")
	}
	cmd.Path = filepath.Join(sys, "System32", "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd.exe /d /v:off /c " + line.String()}
	return nil
}

// isBatch: Windows drops trailing dots and spaces from a file name, and a ":stream" names the same file.
func isBatch(full string) bool {
	base, _, _ := strings.Cut(filepath.Base(full), ":")
	ext := filepath.Ext(strings.TrimRight(base, ". "))
	return strings.EqualFold(ext, ".bat") || strings.EqualFold(ext, ".cmd")
}
