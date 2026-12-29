package interp

// A path built at run time comes from input or from an answer, so even where the folder is allowed it may not
// reach the .env file, the data folder or the program's own files.

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/peers"
)

// literal reports that x is a string with nothing put into it.
func literal(x ast.Expr) bool {
	if c, ok := x.(*ast.Chain); ok && len(c.Steps) == 0 {
		x = c.Head
	}
	str, ok := x.(*ast.Str)
	return ok && !slices.ContainsFunc(str.Parts, func(p ast.StrPart) bool { return p.X != nil })
}

// plainName is p as Windows reads a file name: no ":stream", no trailing dots or spaces, any case. It is used
// everywhere: refusing ".ENV" elsewhere costs nothing.
func plainName(p string) string {
	vol := filepath.VolumeName(p)
	parts := strings.Split(filepath.ToSlash(p[len(vol):]), "/")
	for i, c := range parts {
		c, _, _ = strings.Cut(c, ":")
		parts[i] = strings.TrimRight(c, ". ")
	}
	return strings.ToLower(filepath.ToSlash(vol) + strings.Join(parts, "/"))
}

func sameFile(a os.FileInfo, path string) bool {
	b, err := os.Stat(path)
	return a != nil && err == nil && os.SameFile(a, b)
}

// linked is p and, when it is a link, where that leads, which need not exist yet.
func linked(p string) []string {
	out := []string{p}
	for range 10 {
		to, err := os.Readlink(p)
		if err != nil {
			break
		}
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(p), to)
		}
		p = filepath.Clean(to)
		out = append(out, p)
	}
	return out
}

// protected reports that abs is a file a built path may not reach.
func (f *frame) protected(abs string) bool {
	p := f.rt.Prog
	data := []string{filepath.Join(p.Dir, ".ostio"), filepath.Join(p.Dir, "."+disk.OldName)}
	if env := os.Getenv("OSTIO_DATA_DIR"); env != "" { // as the command reads it
		if d, err := filepath.Abs(env); err == nil {
			allowed := func(dir string) bool {
				rel, err := filepath.Rel(dir, d)
				return err == nil && filepath.IsLocal(rel)
			}
			if slices.ContainsFunc(f.perms.Read, allowed) || slices.ContainsFunc(f.perms.Write, allowed) {
				data = append(data, d)
			}
		}
	}
	files := []string{filepath.Join(p.Dir, ".env")}
	for _, file := range p.Files {
		q := filepath.FromSlash(file.Path) // as messages name it: from the entry file's folder
		if !filepath.IsAbs(q) {
			q = filepath.Join(p.Dir, q)
		}
		files = append(files, q)
	}
	targets := linked(abs)
	for _, t := range targets { // by name, which also covers a file that does not exist yet
		n := plainName(t)
		if parts := strings.Split(n, "/"); parts[len(parts)-1] == ".env" || slices.Contains(parts, ".ostio") || slices.Contains(parts, "."+disk.OldName) {
			return true
		}
		if slices.ContainsFunc(files, func(q string) bool { return plainName(q) == n }) ||
			slices.ContainsFunc(data, func(d string) bool { return n == plainName(d) || strings.HasPrefix(n, plainName(d)+"/") }) {
			return true
		}
	}
	// by the file itself, which covers short names, hard links and linked folders
	var guarded []os.FileInfo
	for _, q := range files {
		if i, err := os.Stat(q); err == nil {
			guarded = append(guarded, i)
		}
	}
	for _, d := range data {
		_ = filepath.WalkDir(d, func(q string, _ fs.DirEntry, err error) error {
			if i, e := os.Stat(q); e == nil {
				guarded = append(guarded, i)
			}
			return nil
		})
	}
	for _, t := range targets {
		for dir := t; ; dir = filepath.Dir(dir) {
			if i, err := os.Stat(dir); err == nil && slices.ContainsFunc(guarded, func(g os.FileInfo) bool { return os.SameFile(g, i) }) {
				return true
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return false
}

// hubClosed is the refusal of a path in the hub folder, which holds the keys of connected agents.
func (f *frame) hubClosed(verb, p string) *errs.Error {
	return errs.New("permission_denied", "nothing may "+verb+" "+f.short(filepath.ToSlash(p), 200)+": it is in the hub folder, which no allow opens",
		"keep your own files in another folder; agents are connected and allowed in the hub: ostio hub")
}

// followed is p with the links on the way followed, the last part too; parts that do not exist stay as written.
func followed(p string) string {
	dir := filepath.Dir(p)
	if dir == p {
		return p
	}
	l := linked(filepath.Join(followed(dir), filepath.Base(p)))
	return l[len(l)-1]
}

// within reports that the plain name p is dir or lies in it; every p is within "".
func within(p, dir string) bool { return dir == "" || p == dir || strings.HasPrefix(p, dir+"/") }

// inHub reports that abs is a hub folder or lies in one (design 5.3), also a file that does not exist yet. The
// folder is not walked: it can hold thousands of files.
func inHub(abs string) bool {
	targets := []string{abs, followed(followed(abs))}
	// a hub may run with a folder that this process was not told of: its lock file shows it
	for _, t := range targets {
		for a := t; ; a = filepath.Dir(a) {
			if i, err := os.Stat(filepath.Join(a, "hub.lock")); err == nil && !i.IsDir() {
				return true
			}
			if a == filepath.Dir(a) {
				break
			}
		}
	}
	dir, err := peers.Dir()
	if err != nil {
		return false // no home folder, so no hub folder of our own
	}
	for _, t := range targets {
		if within(plainName(t), plainName(dir)) || within(plainName(t), plainName(followed(dir))) {
			return true
		}
	}
	// by the file itself, which covers short names and linked folders: the deepest part of the folder's path that
	// exists, and the rest of it by name
	rest := ""
	for {
		if info, err := os.Stat(dir); err == nil {
			for _, t := range targets {
				for a := t; ; a = filepath.Dir(a) {
					if sameFile(info, a) {
						if rel, err := filepath.Rel(a, t); err == nil && within(plainName(rel), plainName(rest)) {
							return true
						}
					}
					if a == filepath.Dir(a) {
						break
					}
				}
			}
			return false
		}
		if dir == filepath.Dir(dir) {
			return false
		}
		rest, dir = filepath.Join(filepath.Base(dir), rest), filepath.Dir(dir)
	}
}

// named reports that an allow of this action names the very file abs.
func (f *frame) named(abs string, write bool) bool {
	if f.act == nil {
		return false
	}
	info, _ := os.Stat(abs)
	for _, a := range f.act.Allows {
		if a.Kind != "write" && (write || a.Kind != "read") {
			continue
		}
		for _, v := range a.Values {
			q := f.perms.Abs(v)
			if plainName(q) == plainName(abs) || sameFile(info, q) {
				return true
			}
		}
	}
	return false
}
