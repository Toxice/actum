// Package deploy writes the Dockerfile for `actum deploy` and runs the Railway CLI. It never reads .env.
package deploy

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/program"
)

// Package variables so tests can replace the PATH lookup and the command, and never run a real railway.
var lookPath = exec.LookPath

var runCmd = func(dir string, stdout, stderr io.Writer, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Dir, c.Stdout, c.Stderr = dir, stdout, stderr
	return c.Run()
}

// entryPat is the set of characters allowed in the entry name, because the CMD line runs it inside sh -c.
var entryPat = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

const cmdTemplate = `CMD ["sh", "-c", "actum serve %s --http 0.0.0.0:${PORT:-8080}"]`

// WriteDockerfile writes dir/Dockerfile for the entry file (a name relative to dir). It reports false and
// leaves the file alone when a Dockerfile already exists. It uses the local actum-linux binary when dir has one.
func WriteDockerfile(dir, entry string) (bool, error) {
	if !entryPat.MatchString(entry) {
		return false, errs.New("bad_entry",
			fmt.Sprintf("the file name %q has characters the Dockerfile cannot take", entry),
			"rename the file to use letters, digits, . _ - only")
	}
	cmd := fmt.Sprintf(cmdTemplate, entry)
	var text string
	if _, err := os.Stat(filepath.Join(dir, "actum-linux")); err == nil {
		text = "FROM alpine:3.21\n" +
			"COPY actum-linux /usr/local/bin/actum\n" +
			"RUN chmod +x /usr/local/bin/actum\n" +
			"WORKDIR /app\n" +
			"COPY . .\n" +
			"ENV ACTUM_DATA_DIR=/data\n" + cmd + "\n"
	} else {
		text = "FROM golang:1.27-alpine AS build\n" +
			"RUN go install github.com/toxice/actum/cmd/actum@latest\n" +
			"FROM alpine:3.21\n" +
			"COPY --from=build /go/bin/actum /usr/local/bin/actum\n" +
			"WORKDIR /app\n" +
			"COPY . .\n" +
			"ENV ACTUM_DATA_DIR=/data\n" + cmd + "\n"
	}
	f, err := os.OpenFile(filepath.Join(dir, "Dockerfile"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if os.IsExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errs.New("write_failed", err.Error(), "check that the folder is writable")
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return false, errs.New("write_failed", err.Error(), "check that the folder is writable")
	}
	if err := f.Close(); err != nil {
		return false, errs.New("write_failed", err.Error(), "check that the folder is writable")
	}
	return true, nil
}

// Instructions lists the Railway variables to set (declared secret names and ACTUM_TOKEN, sorted) and the
// volume command. It never reads a value.
func Instructions(p *program.Program) string {
	set := map[string]bool{"ACTUM_TOKEN": true}
	for name := range p.Secrets {
		set[name] = true
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("Next steps for Railway. actum never reads or prints the values; you set them.\n")
	b.WriteString("1. Set these variables (dashboard, or railway variables --set NAME=<value>):\n")
	for _, n := range names {
		if n == "ACTUM_TOKEN" {
			b.WriteString("     ACTUM_TOKEN  required: the server binds 0.0.0.0, so every request must send this token\n")
		} else {
			b.WriteString("     " + n + "\n")
		}
	}
	b.WriteString("2. Add a volume at /data, so the store and the run log survive redeploys:\n")
	b.WriteString("     railway volume add --mount-path /data\n")
	return b.String()
}

// Up runs `railway up` in dir with its output streamed. It reports found=false, and runs nothing, when railway is not on PATH.
func Up(dir string, stdout, stderr io.Writer) (bool, error) {
	if _, err := lookPath("railway"); err != nil {
		return false, nil
	}
	if err := runCmd(dir, stdout, stderr, "railway", "up"); err != nil {
		return true, errs.New("railway_failed", "railway up failed: "+err.Error(),
			"read the output above, fix the cause, then run: railway up")
	}
	return true, nil
}
