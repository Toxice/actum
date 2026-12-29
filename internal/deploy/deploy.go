// Package deploy writes the Dockerfile and ignore files for `ostio deploy` and runs the Railway CLI. It never reads .env values.
package deploy

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/program"
)

// Package variables so tests can replace the PATH lookup and the command, and never run a real railway.
var lookPath = exec.LookPath

var runCmd = func(c *exec.Cmd) error { return c.Run() }

// entryPat is the set of characters allowed in the entry name, because the CMD line runs it inside sh -c.
// The first character may not be "-", or sh would read the name as a flag.
var entryPat = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)

const cmdTemplate = `CMD ["sh", "-c", "ostio serve %s --http 0.0.0.0:${PORT:-8080}"]`

// ignoreText keeps secrets and the local store out of the build context. ostio-linux is not listed: the local-binary variant needs it.
const ignoreText = "**/.env\n**/[.][eE][nN][vV]\n.ostio/\n**/.ostio/\n**/." + disk.OldName + "/\n"

// writeNew creates path with text unless it already exists. It reports whether it wrote the file.
func writeNew(path, text string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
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

// WriteDockerfile writes dir/Dockerfile for the entry file (a name relative to dir). It reports false and
// leaves the file alone when a Dockerfile already exists. Otherwise it needs the local ostio-linux binary in dir
// (scripts/build.sh makes it) and stops with missing_binary when that is absent.
// shortcut: no Dockerfile that builds ostio itself; restore the `go install github.com/toxice/ostio-cli/cmd/ostio@latest` variant once the module is published.
func WriteDockerfile(dir, entry string) (bool, error) {
	if !entryPat.MatchString(entry) {
		return false, errs.New("bad_entry",
			fmt.Sprintf("the file name %q has characters the Dockerfile cannot take", entry),
			"rename the file to use letters, digits, . _ - only, and do not start it with -")
	}
	if _, err := os.Stat(filepath.Join(dir, "Dockerfile")); err == nil {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(dir, "ostio-linux")); err != nil {
		return false, errs.New("missing_binary", "there is no ostio-linux next to "+entry+", and ostio is not published yet, so Railway cannot build it",
			"run scripts/build.sh and copy dist/ostio-linux next to "+entry+", then run deploy again")
	}
	text := "FROM alpine:3.21\n" +
		"COPY ostio-linux /usr/local/bin/ostio\n" +
		"RUN chmod +x /usr/local/bin/ostio\n" +
		"WORKDIR /app\n" +
		"COPY . .\n" +
		"ENV OSTIO_DATA_DIR=/data\n" + fmt.Sprintf(cmdTemplate, entry) + "\n"
	return writeNew(filepath.Join(dir, "Dockerfile"), text)
}

// WriteIgnoreFiles writes dir/.dockerignore and dir/.railwayignore, each only if absent, so .env and .ostio/
// are neither copied into the image nor uploaded. It returns the names it wrote.
func WriteIgnoreFiles(dir string) ([]string, error) {
	var wrote []string
	for _, name := range []string{".dockerignore", ".railwayignore"} {
		ok, err := writeNew(filepath.Join(dir, name), ignoreText)
		if err != nil {
			return wrote, err
		}
		if ok {
			wrote = append(wrote, name)
		}
	}
	return wrote, nil
}

// checkEnvIgnored refuses when a .env file, in this folder or below and in any letter case, would be uploaded by
// `railway up` or copied into the image. The upload is judged by .railwayignore, else .gitignore; the image by
// .dockerignore, which a Dockerfile's `COPY . .` needs.
func checkEnvIgnored(dir string) error {
	var found []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), ".env") {
			rel, rerr := filepath.Rel(dir, p)
			if rerr != nil {
				return rerr
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return errs.New("read_failed", err.Error(), "check that the folder can be read, so no .env in it is missed")
	}
	if len(found) == 0 {
		return nil
	}
	read := func(name string) (string, bool, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			return "", false, nil
		}
		if err != nil {
			return "", false, errs.New("read_failed", err.Error(), "check that "+name+" is readable")
		}
		return string(b), true, nil
	}
	upName := ".railwayignore"
	up, ok, err := read(upName)
	if err == nil && !ok {
		upName = ".gitignore"
		up, _, err = read(upName)
	}
	if err != nil {
		return err
	}
	image, hasImage, err := read(".dockerignore")
	if err != nil {
		return err
	}
	_, dockerErr := os.Stat(filepath.Join(dir, "Dockerfile"))
	for _, rel := range found {
		name := ""
		if !ignored(up, rel, false) {
			name = upName
		} else if (hasImage || dockerErr == nil) && !ignored(image, rel, true) {
			name = ".dockerignore"
		}
		if name != "" {
			return errs.New("secret_upload", "railway up would upload "+rel+", which holds your secrets",
				"add the line **/[.][eE][nN][vV] to "+name+" (with no later ! line that takes it back), then run: railway up")
		}
	}
	return nil
}

// ignored reports whether the rules leave out the file at rel: the last line that matches it or a folder above
// it decides. Docker's patterns start at the root; git's without a slash match at any depth.
// shortcut: a ! line with ** in its middle counts as matching, which only refuses more.
func ignored(rules, rel string, docker bool) bool {
	out := false
	for _, line := range strings.Split(rules, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		pat, negated := strings.CutPrefix(line, "!")
		dirOnly := strings.HasSuffix(pat, "/")
		pat = strings.TrimSuffix(pat, "/")
		anchored := docker || strings.Contains(pat, "/")
		pat = strings.TrimPrefix(pat, "/")
		if rest, ok := strings.CutPrefix(pat, "**/"); ok {
			pat, anchored = rest, false
		}
		hit := negated && strings.Contains(pat, "**")
		parts := strings.Split(rel, "/")
		for i := range parts {
			if dirOnly && !docker && i == len(parts)-1 {
				break // "x/" names a folder, not the file
			}
			name := parts[i]
			if anchored {
				name = strings.Join(parts[:i+1], "/")
			}
			if ok, _ := path.Match(pat, name); ok {
				hit = true
			}
		}
		if hit {
			out = !negated
		}
	}
	return out
}

// Variables lists the Railway variables to set, sorted: declared secrets, settings with no default (the server
// does not start without them), the key of the server block's model and OSTIO_TOKEN. It never reads a value.
func Variables(p *program.Program) []string {
	set := map[string]bool{"OSTIO_TOKEN": true}
	for name := range p.Secrets {
		set[name] = true
	}
	for name, s := range p.Settings {
		if !s.HasDefault {
			set[name] = true
		}
	}
	if s := p.Server; s != nil && s.Model != "" {
		if v, _, err := p.Vendor(s.Model); err == nil && slices.Contains(program.LLMKeys, v.Key) {
			set[v.Key] = true
		}
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// VolumeCommand adds the volume that keeps the store and the run log across redeploys.
const VolumeCommand = "railway volume add --mount-path /data"

// Instructions lists the Railway variables to set and the volume command. It never reads a value.
func Instructions(p *program.Program) string {
	names := Variables(p)
	var b strings.Builder
	b.WriteString("Next steps for Railway. ostio never reads or prints the values; you set them.\n")
	b.WriteString("1. Set these variables (dashboard, or railway variable set NAME=<value>):\n")
	for _, n := range names {
		if n == "OSTIO_TOKEN" {
			b.WriteString("     OSTIO_TOKEN  required: the server binds 0.0.0.0, so every request must send this token\n")
		} else {
			b.WriteString("     " + n + "\n")
		}
	}
	b.WriteString("2. Add a volume at /data, so the store and the run log survive redeploys:\n")
	b.WriteString("     " + VolumeCommand + "\n")
	return b.String()
}

// Up runs `railway up` in dir with its output streamed. It refuses first when .env would be uploaded.
// It reports found=false, and runs nothing, when railway is not on PATH.
// hide names the variables railway does not get: the program's secrets (program.SecretEnv).
func Up(dir string, stdout, stderr io.Writer, hide ...string) (bool, error) {
	if err := checkEnvIgnored(dir); err != nil {
		return false, err
	}
	if _, err := lookPath("railway"); err != nil {
		return false, nil
	}
	c := exec.Command("railway", "up")
	c.Dir, c.Stdout, c.Stderr, c.Env = dir, stdout, stderr, host.ChildEnv(hide)
	if err := runCmd(c); err != nil {
		return true, errs.New("railway_failed", "railway up failed: "+err.Error(),
			"read the output above, fix the cause, then run: railway up")
	}
	return true, nil
}
