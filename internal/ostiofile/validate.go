package ostiofile

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/toxice/ostio-cli/internal/check"
	"github.com/toxice/ostio-cli/internal/errs"
)

type blockSpec struct {
	labelled bool
	fields   []string
}

var (
	blockNames = []string{"project", "transport", "load", "slot", "role"}
	schema     = map[string]blockSpec{
		"project":   {labelled: true, fields: []string{"description"}},
		"transport": {labelled: false, fields: []string{"mode", "relay", "url"}},
		"load":      {labelled: false, fields: []string{"files"}},
		"slot":      {labelled: true, fields: []string{"description"}},
		"role":      {labelled: true, fields: []string{"allow", "sessions", "per_hour"}},
	}
	forbiddenKeys = map[string]bool{
		"key": true, "keys": true, "hub_key": true, "token": true,
		"secret": true, "secrets": true, "invite": true, "peers": true,
		"members": true, "trust": true, "password": true, "exec": true, "run": true,
	}
	projectNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	b64RunRe      = regexp.MustCompile(`[A-Za-z0-9_-]+`)
)

func unknownName(pos errs.Pos, name, kind string, allowed []string) *errs.Error {
	if forbiddenKeys[strings.ToLower(name)] {
		return errs.At(pos, "forbidden_field",
			strconv.Quote(name)+" is not allowed in an Ostiofile",
			"keys, secrets, peers and commands never live in Git; remove "+strconv.Quote(name)+" and pair locally with ostio pair")
	}
	fix := "allowed " + kind + "s: " + strings.Join(allowed, ", ")
	if hint := check.Closest(name, allowed); hint != "" {
		fix = "did you mean " + strconv.Quote(hint) + "? " + fix
	}
	return errs.At(pos, "unknown_field", "unknown "+kind+" "+strconv.Quote(name), fix)
}

func parse(name string, src []byte, opt Options) (*File, []*errs.Error) {
	if len(src) > MaxSize {
		return nil, []*errs.Error{errs.At(errs.Pos{File: name, Line: 1, Col: 1}, "too_large",
			fmt.Sprintf("Ostiofile is %d bytes (limit %d)", len(src), MaxSize),
			"keep the Ostiofile small and move tool code into .act files")}
	}
	toks, lerr := lex(name, src)
	if lerr != nil {
		return nil, []*errs.Error{lerr}
	}
	p := &syntax{toks: toks}
	blocks := p.file()
	if len(blocks) == 0 && len(p.errs) > 0 {
		return nil, p.errs
	}

	v := &validator{opt: opt, errs: p.errs, slotNames: map[string]errs.Pos{}, roleNames: map[string]errs.Pos{}}
	f := v.validate(name, blocks)
	if len(v.errs) > 0 {
		return nil, v.errs
	}
	return f, nil
}

type validator struct {
	opt       Options
	errs      []*errs.Error
	hasProj   bool
	projPos   errs.Pos
	hasTrans  bool
	transPos  errs.Pos
	hasLoad   bool
	loadPos   errs.Pos
	slotNames map[string]errs.Pos
	roleNames map[string]errs.Pos
}

func (v *validator) add(e *errs.Error) {
	if e != nil {
		v.errs = append(v.errs, e)
	}
}

func (v *validator) validate(name string, blocks []block) *File {
	f := &File{}
	type roleEntry struct {
		idx         int
		sessionPos  []errs.Pos
		sessionName []string
	}
	var roles []roleEntry

	for _, b := range blocks {
		spec := schema[b.name]
		if spec.labelled && !b.labelled {
			v.add(errs.At(b.pos, "parse_error", b.name+" needs a quoted name", `write `+b.name+` "name" { ... }`))
			continue
		}
		if !spec.labelled && b.labelled {
			v.add(errs.At(b.labelPos, "parse_error", b.name+" does not take a name", `write `+b.name+` { ... }`))
			continue
		}
		if b.labelled {
			v.checkSecretString(b.labelPos, b.label)
		}

		fields := v.collectFields(b, spec.fields)
		switch b.name {
		case "project":
			if v.hasProj {
				v.add(errs.At(b.pos, "duplicate_name", "project is already declared at "+v.projPos.String(), "keep only one project block"))
				continue
			}
			v.hasProj, v.projPos = true, b.pos
			if !projectNameRe.MatchString(b.label) {
				v.add(errs.At(b.labelPos, "bad_name", "project name "+strconv.Quote(b.label)+" must match ^[a-z][a-z0-9_-]{0,63}$",
					`use lowercase letters, digits, - or _ starting with a letter, e.g. project "my-app"`))
			}
			f.Project.Name = b.label
			if fld, ok := fields["description"]; ok {
				if s, ok := v.expectString(fld); ok {
					f.Project.Description = s
				}
			}

		case "transport":
			if v.hasTrans {
				v.add(errs.At(b.pos, "duplicate_name", "transport is already declared at "+v.transPos.String(), "keep only one transport block"))
				continue
			}
			v.hasTrans, v.transPos = true, b.pos
			f.Transport = v.validateTransport(b.pos, fields)

		case "load":
			if v.hasLoad {
				v.add(errs.At(b.pos, "duplicate_name", "load is already declared at "+v.loadPos.String(), "combine all paths into one load block"))
				continue
			}
			v.hasLoad, v.loadPos = true, b.pos
			if fld, ok := fields["files"]; ok {
				f.Load = v.validateLoadFiles(fld)
			}

		case "slot":
			if !errs.Snake.MatchString(b.label) {
				v.add(errs.At(b.labelPos, "bad_name", "slot name "+strconv.Quote(b.label)+" must be snake_case",
					`use lowercase letters, digits and underscores, e.g. slot "backend"`))
			} else if prev, dup := v.slotNames[b.label]; dup {
				v.add(errs.At(b.labelPos, "duplicate_name", "slot "+strconv.Quote(b.label)+" is already declared at "+prev.String(),
					"give each slot a distinct name"))
			} else {
				v.slotNames[b.label] = b.labelPos
			}
			slot := Slot{Name: b.label}
			if fld, ok := fields["description"]; ok {
				if s, ok := v.expectString(fld); ok {
					slot.Description = s
				}
			}
			f.Slots = append(f.Slots, slot)

		case "role":
			if !errs.Snake.MatchString(b.label) {
				v.add(errs.At(b.labelPos, "bad_name", "role name "+strconv.Quote(b.label)+" must be snake_case",
					`use lowercase letters, digits and underscores, e.g. role "teammate"`))
			} else if prev, dup := v.roleNames[b.label]; dup {
				v.add(errs.At(b.labelPos, "duplicate_name", "role "+strconv.Quote(b.label)+" is already declared at "+prev.String(),
					"give each role a distinct name"))
			} else {
				v.roleNames[b.label] = b.labelPos
			}
			role := Role{Name: b.label, PerHour: DefaultPerHour}
			if fld, ok := fields["allow"]; ok {
				role.Allow = v.validateAllow(fld)
			}
			var re roleEntry
			if fld, ok := fields["sessions"]; ok {
				role.Sessions, re.sessionPos = v.validateSessions(fld)
				re.sessionName = role.Sessions
			}
			if fld, ok := fields["per_hour"]; ok {
				if n, ok := v.expectInt(fld); ok {
					if n < 1 || n > 3600 {
						v.add(errs.At(fld.val.pos, "validation_error", fmt.Sprintf("per_hour %d must be between 1 and 3600", n),
							"set per_hour to a number from 1 to 3600 (default 60)"))
					} else {
						role.PerHour = n
					}
				}
			}
			re.idx = len(f.Roles)
			f.Roles = append(f.Roles, role)
			roles = append(roles, re)
		}
	}

	// Cross-block checks.
	eofPos := errs.Pos{File: name, Line: 1, Col: 1}
	if !v.hasProj {
		v.add(errs.At(eofPos, "validation_error", "Ostiofile is missing a project block", `add project "my-project" {}`))
	}
	if !v.hasTrans {
		v.add(errs.At(eofPos, "validation_error", "Ostiofile is missing a transport block", `add transport { relay = "https://relay.example.com" }`))
	}
	if len(f.Roles) == 0 {
		v.add(errs.At(eofPos, "validation_error", "Ostiofile needs at least one role block", `add role "teammate" { allow = [] }`))
	}

	// Validate role.sessions against declared slots (or snake_case when no slots declared).
	declaredSlots := make([]string, 0, len(v.slotNames))
	for s := range v.slotNames {
		declaredSlots = append(declaredSlots, s)
	}
	slices.Sort(declaredSlots)
	for _, re := range roles {
		for i, s := range re.sessionName {
			pos := re.sessionPos[i]
			if len(declaredSlots) > 0 {
				if _, ok := v.slotNames[s]; !ok {
					fix := "declare slot " + strconv.Quote(s) + " {} or pick one of: " + strings.Join(declaredSlots, ", ")
					if hint := check.Closest(s, declaredSlots); hint != "" {
						fix = "did you mean " + strconv.Quote(hint) + "? " + fix
					}
					v.add(errs.At(pos, "unknown_slot", "unknown slot "+strconv.Quote(s), fix))
				}
			} else if !errs.Snake.MatchString(s) {
				v.add(errs.At(pos, "unknown_slot", "session slot "+strconv.Quote(s)+" must be snake_case",
					`use lowercase letters, digits and underscores, e.g. "backend"`))
			}
		}
	}

	return f
}

func (v *validator) collectFields(b block, allowed []string) map[string]field {
	seen := make(map[string]field, len(b.fields))
	for _, fld := range b.fields {
		if !slices.Contains(allowed, fld.name) {
			v.add(unknownName(fld.pos, fld.name, "field", allowed))
			continue
		}
		if prev, dup := seen[fld.name]; dup {
			v.add(errs.At(fld.pos, "duplicate_name", "field "+strconv.Quote(fld.name)+" is already set at "+prev.pos.String(),
				"remove the duplicate "+fld.name+" line"))
			continue
		}
		seen[fld.name] = fld
	}
	return seen
}

func (v *validator) expectString(fld field) (string, bool) {
	if fld.val.kind != vString {
		v.add(errs.At(fld.val.pos, "validation_error", fld.name+" must be a string", `write `+fld.name+` = "..."`))
		return "", false
	}
	v.checkSecretString(fld.val.pos, fld.val.str)
	return fld.val.str, true
}

func (v *validator) expectInt(fld field) (int, bool) {
	if fld.val.kind != vInt {
		v.add(errs.At(fld.val.pos, "validation_error", fld.name+" must be a whole number", `write `+fld.name+` = 60`))
		return 0, false
	}
	return fld.val.num, true
}

func (v *validator) expectStringList(fld field) ([]value, bool) {
	if fld.val.kind != vList {
		v.add(errs.At(fld.val.pos, "validation_error", fld.name+" must be a list of strings", `write `+fld.name+` = ["..."]`))
		return nil, false
	}
	out := make([]value, 0, len(fld.val.list))
	ok := true
	for _, item := range fld.val.list {
		if item.kind != vString {
			v.add(errs.At(item.pos, "validation_error", "entries in "+fld.name+" must be strings", `quote each item like "value"`))
			ok = false
			continue
		}
		v.checkSecretString(item.pos, item.str)
		out = append(out, item)
	}
	return out, ok
}

func (v *validator) checkSecretString(pos errs.Pos, s string) {
	low := strings.ToLower(s)
	if strings.Contains(low, "ostio-pair://") || strings.Contains(low, "/connect#") {
		v.add(errs.At(pos, "secret_in_manifest", "pairing and connect links must never appear in an Ostiofile",
			"remove the link; share pairing codes out of band and run ostio pair locally"))
		return
	}
	for _, tok := range b64RunRe.FindAllString(s, -1) {
		if looksLikeHubKey(tok) {
			v.add(errs.At(pos, "secret_in_manifest", "key-like token found in Ostiofile",
				"never put hub keys, tokens or secrets in Git; remove it from the Ostiofile"))
			return
		}
	}
}

// looksLikeHubKey detects a 43-character raw base64url X25519 key (32 bytes) while avoiding false positives on
// normal prose or hyphenated identifiers.
func looksLikeHubKey(tok string) bool {
	if len(tok) != 43 {
		return false
	}
	var hasUpper, hasLower, hasDigit bool
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		switch {
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= '0' && c <= '9':
			hasDigit = true
		}
	}
	classes := 0
	if hasUpper {
		classes++
	}
	if hasLower {
		classes++
	}
	if hasDigit {
		classes++
	}
	if classes < 2 {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(tok)
	return err == nil && len(b) == 32
}

func (v *validator) validateTransport(blockPos errs.Pos, fields map[string]field) Transport {
	var t Transport
	var modePos, relayPos, urlPos errs.Pos
	var hasMode, hasRelay, hasURL bool

	if fld, ok := fields["mode"]; ok {
		if s, ok := v.expectString(fld); ok {
			t.Mode, modePos, hasMode = s, fld.val.pos, true
			if s != ModeRelay && s != ModeDirect {
				v.add(errs.At(modePos, "validation_error", "transport mode "+strconv.Quote(s)+" is not supported",
					`use mode = "relay" or mode = "direct"`))
			}
		}
	}
	if fld, ok := fields["relay"]; ok {
		if s, ok := v.expectString(fld); ok {
			t.Relay, relayPos, hasRelay = s, fld.val.pos, true
		}
	}
	if fld, ok := fields["url"]; ok {
		if s, ok := v.expectString(fld); ok {
			t.URL, urlPos, hasURL = s, fld.val.pos, true
		}
	}

	if hasRelay && hasURL {
		v.add(errs.At(blockPos, "validation_error", "transport cannot set both relay and url",
			`set relay = "https://..." for relay mode, or url = "https://..." for direct mode`))
		return t
	}
	if !hasRelay && !hasURL {
		v.add(errs.At(blockPos, "validation_error", "transport must set either relay or url",
			`add relay = "https://relay.example.com" (or url = "https://..." for direct mode)`))
		return t
	}

	if !hasMode {
		if hasRelay {
			t.Mode = ModeRelay
		} else {
			t.Mode = ModeDirect
		}
	} else {
		if t.Mode == ModeRelay && !hasRelay {
			v.add(errs.At(blockPos, "validation_error", `transport mode "relay" requires a relay address`,
				`set relay = "https://relay.example.com" and remove url`))
		}
		if t.Mode == ModeDirect && !hasURL {
			v.add(errs.At(blockPos, "validation_error", `transport mode "direct" requires a url`,
				`set url = "https://door.example.com" and remove relay`))
		}
	}

	if hasRelay {
		if norm, ok := v.validateOrigin(relayPos, t.Relay, "relay", v.opt.AllowInsecureLocalRelay); ok {
			t.Relay = norm
		}
	}
	if hasURL {
		if norm, ok := v.validateOrigin(urlPos, t.URL, "url", v.opt.AllowInsecureLocalRelay); ok {
			t.URL = norm
		}
	}
	return t
}

func (v *validator) validateOrigin(pos errs.Pos, raw, fieldName string, allowLocalHTTP bool) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		v.add(errs.At(pos, "bad_relay", fieldName+" "+strconv.Quote(raw)+" is not a valid origin URL",
			`write an origin like "https://relay.example.com"`))
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		v.add(errs.At(pos, "bad_relay", fieldName+" "+strconv.Quote(raw)+" has no host",
			`write an origin like "https://relay.example.com"`))
		return "", false
	}
	if u.User != nil {
		v.add(errs.At(pos, "bad_relay", fieldName+" must not include a username or password",
			"remove userinfo from the URL; authentication uses your local hub key"))
		return "", false
	}
	if u.RawQuery != "" || strings.Contains(raw, "?") {
		v.add(errs.At(pos, "bad_relay", fieldName+" must not include a query string",
			"use only scheme and host, e.g. \"https://relay.example.com\""))
		return "", false
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		v.add(errs.At(pos, "bad_relay", fieldName+" must not include a URL fragment",
			"remove the #fragment; secrets and invite links do not belong in Ostiofile"))
		return "", false
	}
	if u.Path != "" && u.Path != "/" {
		v.add(errs.At(pos, "bad_relay", fieldName+" "+strconv.Quote(raw)+" must be an origin with no path",
			`use only scheme and host, e.g. "https://`+u.Host+`"`))
		return "", false
	}
	switch scheme {
	case "https":
		// always allowed
	case "http":
		isLoopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
		if !allowLocalHTTP || !isLoopback {
			fix := "use https://" + u.Host
			if isLoopback {
				fix += " (or pass --allow-insecure-local-relay for local testing)"
			}
			v.add(errs.At(pos, "bad_relay", fieldName+" must use https://", fix))
			return "", false
		}
	default:
		v.add(errs.At(pos, "bad_relay", fieldName+" scheme "+strconv.Quote(scheme)+" is not supported",
			`use an https:// origin like "https://relay.example.com"`))
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

func (v *validator) validateLoadFiles(fld field) []string {
	items, _ := v.expectStringList(fld)
	seen := map[string]errs.Pos{}
	var out []string
	for _, it := range items {
		raw := it.str
		if raw == "" {
			v.add(errs.At(it.pos, "path_escape", "load.files entry cannot be empty",
				`write a relative path like "./tools/repo.act"`))
			continue
		}
		if strings.ContainsAny(raw, "*?[") {
			v.add(errs.At(it.pos, "wildcard", "wildcards are not allowed in load.files: "+strconv.Quote(raw),
				"list each .act file or folder explicitly"))
			continue
		}
		if isAbsolutePath(raw) {
			v.add(errs.At(it.pos, "path_escape", "load.files path "+strconv.Quote(raw)+" must be relative to the project root",
				`use a relative path like "./tools/repo.act"`))
			continue
		}
		slashed := strings.ReplaceAll(raw, `\`, "/")
		cleaned := path.Clean(slashed)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
			v.add(errs.At(it.pos, "path_escape", "load.files path "+strconv.Quote(raw)+" escapes the project root",
				"only load .act files inside the repository"))
			continue
		}
		if prev, dup := seen[cleaned]; dup {
			v.add(errs.At(it.pos, "duplicate_name", "load.files lists "+strconv.Quote(cleaned)+" again (first at "+prev.String()+")",
				"remove the duplicate entry"))
			continue
		}
		seen[cleaned] = it.pos
		out = append(out, cleaned)
	}
	return out
}

func isAbsolutePath(raw string) bool {
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return true
	}
	// Windows drive letter like C:/... or C:\...
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return true
	}
	return false
}

func (v *validator) validateAllow(fld field) []string {
	items, _ := v.expectStringList(fld)
	seen := map[string]errs.Pos{}
	var out []string
	for _, it := range items {
		s := it.str
		if strings.ContainsAny(s, "*?") {
			v.add(errs.At(it.pos, "wildcard", "wildcards are not allowed in role.allow: "+strconv.Quote(s),
				`name every allowed action explicitly as "agent/action"`))
			continue
		}
		parts := strings.Split(s, "/")
		if len(parts) != 2 || !errs.Snake.MatchString(parts[0]) || !errs.Snake.MatchString(parts[1]) {
			v.add(errs.At(it.pos, "validation_error", "allow entry "+strconv.Quote(s)+" must be \"agent/action\" in snake_case",
				`write "agent/action", e.g. "repo/search"`))
			continue
		}
		if prev, dup := seen[s]; dup {
			v.add(errs.At(it.pos, "duplicate_name", "allow entry "+strconv.Quote(s)+" is already listed at "+prev.String(),
				"remove the duplicate entry"))
			continue
		}
		seen[s] = it.pos
		out = append(out, s)
	}
	return out
}

func (v *validator) validateSessions(fld field) ([]string, []errs.Pos) {
	items, _ := v.expectStringList(fld)
	seen := map[string]errs.Pos{}
	var out []string
	var poses []errs.Pos
	for _, it := range items {
		s := it.str
		if strings.ContainsAny(s, "*?") {
			v.add(errs.At(it.pos, "wildcard", "wildcards are not allowed in role.sessions: "+strconv.Quote(s),
				"list each allowed session slot name explicitly"))
			continue
		}
		if prev, dup := seen[s]; dup {
			v.add(errs.At(it.pos, "duplicate_name", "session "+strconv.Quote(s)+" is already listed at "+prev.String(),
				"remove the duplicate entry"))
			continue
		}
		seen[s] = it.pos
		out = append(out, s)
		poses = append(poses, it.pos)
	}
	return out, poses
}

// escapeString writes s in Ostiofile double-quoted form using only the four escapes the lexer reads.
func escapeString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func writeStringList(b *bytes.Buffer, items []string) {
	b.WriteByte('[')
	for i, s := range items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(escapeString(s))
	}
	b.WriteByte(']')
}

func canonical(f *File) []byte {
	if f == nil {
		return nil
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "ostiofile %d\n\n", Version)

	// project
	fmt.Fprintf(&b, "project %s {\n", escapeString(f.Project.Name))
	if f.Project.Description != "" {
		fmt.Fprintf(&b, "  description = %s\n", escapeString(f.Project.Description))
	}
	b.WriteString("}\n\n")

	// transport
	b.WriteString("transport {\n")
	fmt.Fprintf(&b, "  mode = %s\n", escapeString(f.Transport.Mode))
	if f.Transport.Relay != "" {
		fmt.Fprintf(&b, "  relay = %s\n", escapeString(f.Transport.Relay))
	}
	if f.Transport.URL != "" {
		fmt.Fprintf(&b, "  url = %s\n", escapeString(f.Transport.URL))
	}
	b.WriteString("}\n")

	// load
	files := sortedUnique(f.Load)
	if len(files) > 0 {
		b.WriteString("\nload {\n  files = ")
		writeStringList(&b, files)
		b.WriteString("\n}\n")
	}

	// slots (sorted by name)
	slots := slices.Clone(f.Slots)
	slices.SortFunc(slots, func(a, b Slot) int { return strings.Compare(a.Name, b.Name) })
	for _, sl := range slots {
		fmt.Fprintf(&b, "\nslot %s {\n", escapeString(sl.Name))
		if sl.Description != "" {
			fmt.Fprintf(&b, "  description = %s\n", escapeString(sl.Description))
		}
		b.WriteString("}\n")
	}

	// roles (sorted by name)
	roles := slices.Clone(f.Roles)
	slices.SortFunc(roles, func(a, b Role) int { return strings.Compare(a.Name, b.Name) })
	for _, r := range roles {
		perHour := r.PerHour
		if perHour == 0 {
			perHour = DefaultPerHour
		}
		fmt.Fprintf(&b, "\nrole %s {\n", escapeString(r.Name))
		allow := sortedUnique(r.Allow)
		if len(allow) > 0 {
			b.WriteString("  allow = ")
			writeStringList(&b, allow)
			b.WriteByte('\n')
		}
		sess := sortedUnique(r.Sessions)
		if len(sess) > 0 {
			b.WriteString("  sessions = ")
			writeStringList(&b, sess)
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "  per_hour = %d\n", perHour)
		b.WriteString("}\n")
	}

	return b.Bytes()
}
