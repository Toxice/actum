package ostiofile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/program"
)

func load(path string, opt Options) (*Manifest, []*errs.Error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot resolve "+path+": "+err.Error(), "check that the Ostiofile path is valid")}
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot read "+path+": "+err.Error(), "run from a repository containing an Ostiofile, or pass -f path/to/Ostiofile")}
	}
	if st.IsDir() {
		return nil, []*errs.Error{errs.New("not_found", path+" is a directory, not an Ostiofile", "pass the path to the Ostiofile itself")}
	}
	if st.Size() > MaxSize {
		return nil, []*errs.Error{errs.New("too_large", fmt.Sprintf("Ostiofile is %d bytes (limit %d)", st.Size(), MaxSize),
			"keep the Ostiofile small and move tool code into .act files")}
	}
	src, err := os.ReadFile(abs)
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot read "+path+": "+err.Error(), "check file permissions")}
	}

	root, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot resolve project root: "+err.Error(), "check the Ostiofile directory")}
	}
	root = filepath.Clean(root)
	if realFile, err := filepath.EvalSymlinks(abs); err == nil {
		if _, ok := relWithin(root, realFile); !ok {
			return nil, []*errs.Error{errs.New("path_escape", "Ostiofile symlink resolves outside its project directory",
				"keep the Ostiofile inside the repository root")}
		}
	}

	f, pes := parse(filepath.Base(abs), src, opt)
	if len(pes) > 0 {
		return nil, pes
	}

	var allErrs []*errs.Error
	addErr := func(e *errs.Error) {
		if e != nil {
			allErrs = append(allErrs, e)
		}
	}

	type candidate struct {
		abs    string
		rel    string
		direct bool
	}
	var cands []candidate
	seenCand := map[string]int{}
	addCand := func(absFile, rel string, direct bool) {
		k := pathKey(rel)
		if idx, ok := seenCand[k]; ok {
			if direct {
				cands[idx].direct = true
			}
			return
		}
		seenCand[k] = len(cands)
		cands = append(cands, candidate{abs: absFile, rel: rel, direct: direct})
	}

	for _, entry := range f.Load {
		target := filepath.Join(root, filepath.FromSlash(entry))
		if _, err := os.Lstat(target); err != nil {
			addErr(errs.New("not_found", "cannot find "+strconv.Quote(entry)+" listed in load.files",
				"check the path or remove it from load.files"))
			continue
		}
		real, rel, e := resolveWithin(root, target, entry)
		if e != nil {
			addErr(e)
			continue
		}
		info, err := os.Stat(real)
		if err != nil {
			addErr(errs.New("not_found", "cannot read "+strconv.Quote(entry)+": "+err.Error(),
				"check that the file exists and is readable"))
			continue
		}
		if info.IsDir() {
			dirEntries, err := os.ReadDir(real)
			if err != nil {
				addErr(errs.New("not_found", "cannot read directory "+strconv.Quote(entry)+": "+err.Error(),
					"check directory permissions"))
				continue
			}
			found := 0
			dirHadErr := false
			for _, de := range dirEntries {
				if de.IsDir() || !isActExt(de.Name()) {
					continue
				}
				childPath := filepath.Join(real, de.Name())
				childReal, childRel, ce := resolveWithin(root, childPath, entry+"/"+de.Name())
				if ce != nil {
					addErr(ce)
					dirHadErr = true
					continue
				}
				cst, err := os.Stat(childReal)
				if err != nil {
					addErr(errs.New("not_found", "cannot read "+strconv.Quote(childRel)+": "+err.Error(),
						"check that the file exists and is readable"))
					dirHadErr = true
					continue
				}
				if cst.IsDir() {
					continue
				}
				found++
				addCand(childReal, childRel, false)
			}
			if found == 0 && !dirHadErr {
				addErr(errs.New("not_found", "folder "+strconv.Quote(entry)+" contains no .act files",
					"add an .act file or remove "+strconv.Quote(entry)+" from load.files"))
			}
			continue
		}
		if !isActExt(entry) || !isActExt(real) {
			addErr(errs.New("validation_error", "load.files entry "+strconv.Quote(entry)+" must be an .act file or folder",
				"only .act files and folders of .act files may be loaded"))
			continue
		}
		addCand(real, rel, true)
	}

	actsByRel := map[string]*Act{}
	agentOwner := map[string]string{} // agent name -> rel
	offered := map[string]bool{}      // "agent/action" -> true

	recordFile := func(absFile, rel string) *Act {
		if a, ok := actsByRel[rel]; ok {
			return a
		}
		raw, err := os.ReadFile(absFile)
		if err != nil {
			addErr(errs.New("not_found", "cannot read "+rel+": "+err.Error(), "check file permissions"))
			return nil
		}
		sum := sha256.Sum256(raw)
		a := &Act{Rel: rel, SHA256: hex.EncodeToString(sum[:])}
		actsByRel[rel] = a
		return a
	}

	for _, c := range cands {
		p, loadErrs := program.Load(c.abs)
		// Check every transitively `use`d file BEFORE reporting anything else, so escapes are always caught as path_escape (G2).
		escaped := false
		for _, pf := range p.Files {
			// Check the file itself.
			pfAbs := filepath.Clean(pf.Path)
			if !filepath.IsAbs(pfAbs) {
				pfAbs = filepath.Clean(filepath.Join(p.Dir, filepath.FromSlash(pf.Path)))
			}
			pfReal, pfRel, pe := resolveWithin(root, pfAbs, pf.Path)
			if pe != nil {
				addErr(pe)
				escaped = true
			} else {
				recordFile(pfReal, pfRel)
			}
			// Check each declared `use` target (catches missing external paths too).
			baseDir := p.FileDir(pf.Path)
			for _, u := range pf.Uses {
				dep := filepath.Clean(filepath.Join(baseDir, filepath.FromSlash(strings.ReplaceAll(u.Path, `\`, "/"))))
				if depReal, depRel, de := resolveWithin(root, dep, u.Path); de != nil {
					if de.Code == "path_escape" {
						addErr(errs.At(u.Pos, "path_escape", "use "+strconv.Quote(u.Path)+" escapes the project root",
							"keep all used .act files inside the repository"))
						escaped = true
					}
				} else {
					recordFile(depReal, depRel)
				}
			}
		}
		if escaped {
			continue
		}

		var hardErrs []*errs.Error
		for _, e := range loadErrs {
			if !e.Warning {
				hardErrs = append(hardErrs, e)
			}
		}
		if len(hardErrs) == 0 {
			for _, e := range check.Check(p) {
				if !e.Warning {
					hardErrs = append(hardErrs, e)
				}
			}
		}
		if len(hardErrs) > 0 {
			allErrs = append(allErrs, hardErrs...)
			continue
		}

		a := recordFile(c.abs, c.rel)
		if a == nil {
			continue
		}
		if p.Server == nil {
			if c.direct {
				addErr(errs.New("validation_error", c.rel+" has no server block",
					`add server "my_agent" { description = "..." } or load its parent folder if it is a library`))
			}
			continue
		}
		if !errs.Snake.MatchString(p.Server.Name) {
			addErr(errs.At(p.Server.Pos, "bad_name", "server name "+strconv.Quote(p.Server.Name)+" must be snake_case",
				`rename the server block to snake_case, e.g. server "my_agent"`))
			continue
		}
		if prev, dup := agentOwner[p.Server.Name]; dup && prev != c.rel {
			addErr(errs.At(p.Server.Pos, "duplicate_name",
				"agent "+strconv.Quote(p.Server.Name)+" is already defined in "+prev,
				"give each .act server block a distinct name"))
			continue
		}
		agentOwner[p.Server.Name] = c.rel
		a.Agent = p.Server.Name
		if p.Server.A2A != nil && len(p.Server.A2A.Actions) > 0 {
			a.Offers = sortedUnique(p.Server.A2A.Actions)
			for _, actName := range a.Offers {
				offered[a.Agent+"/"+actName] = true
			}
		}
		a.Permissions = collectPermissions(p)
	}

	// Validate role.allow entries against real a2a offers only when all loaded files succeeded (or check against known offers).
	if len(allErrs) == 0 {
		allOffers := make([]string, 0, len(offered))
		for k := range offered {
			allOffers = append(allOffers, k)
		}
		slices.Sort(allOffers)
		for _, r := range f.Roles {
			for _, allow := range r.Allow {
				if !offered[allow] {
					fix := "expose it in the server's a2a { actions = [...] } block or remove it from role " + strconv.Quote(r.Name)
					if hint := check.Closest(allow, allOffers); hint != "" {
						fix = "did you mean " + strconv.Quote(hint) + "? " + fix
					}
					addErr(errs.New("unknown_action",
						"role "+strconv.Quote(r.Name)+" allows "+strconv.Quote(allow)+", which no loaded .act file offers over a2a",
						fix))
				}
			}
		}
	}

	if len(allErrs) > 0 {
		return nil, allErrs
	}

	acts := make([]Act, 0, len(actsByRel))
	for _, a := range actsByRel {
		acts = append(acts, *a)
	}
	slices.SortFunc(acts, func(a, b Act) int { return strings.Compare(a.Rel, b.Rel) })

	return &Manifest{
		File:   f,
		Path:   filepath.Join(root, filepath.Base(abs)),
		Root:   root,
		ID:     projectID(root),
		Acts:   acts,
		Digest: computeDigest(f, acts),
	}, nil
}

func projectID(canonicalRoot string) string {
	key := canonicalRoot
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:16]
}

func computeDigest(f *File, acts []Act) string {
	h := sha256.New()
	canon := f.Canonical()
	fmt.Fprintf(h, "ostiofile-digest-v1\nostiofile %d\n", len(canon))
	h.Write(canon)
	h.Write([]byte("\n"))
	for _, a := range acts {
		fmt.Fprintf(h, "act %s %s\n", a.Rel, a.SHA256)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func collectPermissions(p *program.Program) []string {
	var out []string
	for _, act := range p.Actions {
		if act.Kind == "action" {
			out = append(out, p.PermissionList(act)...)
		}
	}
	for s := range p.Secrets {
		out = append(out, "secret "+s)
	}
	return sortedUnique(out)
}

func isActExt(p string) bool { return strings.EqualFold(filepath.Ext(p), ".act") }

func pathKey(rel string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(rel)
	}
	return rel
}

// resolveWithin resolves symlinks on target and guarantees the final path is inside root.
func resolveWithin(root, target, display string) (real, rel string, e *errs.Error) {
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Still check lexical containment so missing paths outside root are reported as path_escape.
			if _, ok := relWithin(root, filepath.Clean(target)); !ok {
				return "", "", errs.New("path_escape", strconv.Quote(display)+" escapes the project root",
					"keep all project files inside the repository root")
			}
			return "", "", errs.New("not_found", "cannot find "+strconv.Quote(display),
				"check that the path exists inside the repository")
		}
		return "", "", errs.New("not_found", "cannot resolve "+strconv.Quote(display)+": "+err.Error(),
			"check the file path and permissions")
	}
	rel, ok := relWithin(root, real)
	if !ok {
		return "", "", errs.New("path_escape", strconv.Quote(display)+" resolves outside the project root",
			"symlinks and relative paths must stay inside the repository")
	}
	return real, rel, nil
}

func relWithin(root, candidate string) (string, bool) {
	r, err := filepath.Rel(root, filepath.Clean(candidate))
	if err != nil || r == "." || r == ".." || filepath.IsAbs(r) {
		return "", false
	}
	if strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(r), true
}
