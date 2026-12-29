package files

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
)

const (
	minSecretLen   = 8
	maxScanTextLen = 10 << 20 // scan UTF-8 files up to 10 MiB for .env secrets & PEM headers
)

var (
	pemKeyRe = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)

	blockedBasenames = map[string]bool{
		".env": true, "id_rsa": true, "id_ed25519": true, "id_ecdsa": true, "id_dsa": true,
		"authorized_keys": true, "credentials.json": true, ".npmrc": true, ".pypirc": true,
		".netrc": true, ".git-credentials": true, "hub_key.json": true, "hub.json": true,
		"reach.json": true, "control.json": true, "projects.json": true, "storage.json": true,
	}
	allowedEnvTemplates = map[string]bool{
		".env.example": true, ".env.sample": true, ".env.template": true,
	}
	blockedExts = map[string]bool{
		".pem": true, ".key": true, ".p12": true, ".pfx": true, ".jks": true, ".kdbx": true,
	}
	scriptOrBinaryExts = map[string]bool{
		".sh": true, ".bash": true, ".zsh": true, ".ps1": true, ".psm1": true,
		".bat": true, ".cmd": true, ".vbs": true, ".exe": true, ".dll": true,
		".msi": true, ".so": true, ".dylib": true, ".app": true, ".dmg": true,
		".deb": true, ".rpm": true, ".jar": true, ".zip": true, ".tar": true,
		".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".7z": true,
		".rar": true, ".sqlite": true, ".db": true, ".bin": true,
	}
	passiveMediaExts = map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
		".gif":  "image/gif",
		".pdf":  "application/pdf",
	}
)

func newPolicyInspector(hubDir string) *PolicyInspector {
	home, _ := os.UserHomeDir()
	return &PolicyInspector{
		MaxSize: MaxBlobSize,
		HubDir:  hubDir,
		HomeDir: home,
	}
}

func (p *PolicyInspector) inspect(path, sessionFolder string) (Inspection, *errs.Error) {
	if strings.TrimSpace(path) == "" {
		return Inspection{}, errs.New("validation_error", "file path cannot be empty", "pass a path with --file <path>")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Inspection{}, errs.New("not_found", "cannot resolve "+path+": "+err.Error(), "check the file path")
	}
	// Resolve symlinks BEFORE checking credential deny-list so symlinking safe.txt -> .env is caught.
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Inspection{}, errs.New("not_found", "cannot find "+path+": "+err.Error(), "check that the file exists")
	}
	real = filepath.Clean(real)

	// Check BOTH the user-supplied name and the resolved symlink target against blocked paths.
	if reason := p.blockedPath(abs); reason != "" {
		return Inspection{}, errs.New("blocked_file", reason, "credential, private key, and Ostio hub files cannot be shared")
	}
	if reason := p.blockedPath(real); reason != "" {
		return Inspection{}, errs.New("blocked_file", reason, "credential, private key, and Ostio hub files cannot be shared")
	}

	st, err := os.Stat(real)
	if err != nil {
		return Inspection{}, errs.New("not_found", "cannot read "+path+": "+err.Error(), "check file permissions")
	}
	if st.IsDir() {
		return Inspection{}, errs.New("validation_error", path+" is a directory, not a file", "attach individual files with --file <path>")
	}
	limit := p.MaxSize
	if limit <= 0 {
		limit = MaxBlobSize
	}
	if st.Size() > limit {
		return Inspection{}, errs.New("too_large",
			fmt.Sprintf("file %s is %d bytes (limit %d bytes)", filepath.Base(real), st.Size(), limit),
			"share a smaller file or raise the configured Shared Space limit")
	}

	f, err := os.Open(real)
	if err != nil {
		return Inspection{}, errs.New("not_found", "cannot open "+path+": "+err.Error(), "check file permissions")
	}
	defer f.Close()

	// Read header for magic-byte sniffing and compute streaming SHA-256 over the full file.
	head := make([]byte, 512)
	n, rerr := io.ReadFull(f, head)
	if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
		return Inspection{}, errs.New("internal_error", "cannot read "+path+": "+rerr.Error(), "try again")
	}
	head = head[:n]

	h := sha256.New()
	h.Write(head)
	// Also buffer up to maxScanTextLen bytes if we might scan UTF-8 text.
	var textBuf bytes.Buffer
	if st.Size() <= maxScanTextLen {
		textBuf.Write(head)
		if _, err := io.Copy(io.MultiWriter(h, &textBuf), f); err != nil {
			return Inspection{}, errs.New("internal_error", "cannot read "+path+": "+err.Error(), "try again")
		}
	} else {
		if _, err := io.Copy(h, f); err != nil {
			return Inspection{}, errs.New("internal_error", "cannot read "+path+": "+err.Error(), "try again")
		}
	}
	sumHex := hex.EncodeToString(h.Sum(nil))

	// Check for PEM private-key header even in binary-looking files (up to scan cap).
	if textBuf.Len() > 0 && pemKeyRe.Match(textBuf.Bytes()) {
		return Inspection{}, errs.New("secret_leak", "file contains a private key block (-----BEGIN ... PRIVATE KEY-----)",
			"remove the private key before sharing this file")
	}

	isUTF8 := textBuf.Len() > 0 && st.Size() <= maxScanTextLen && isLikelyUTF8Text(textBuf.Bytes())
	if st.Size() == 0 {
		isUTF8 = true
	}

	// Scan UTF-8 text files against >=8-char values from sessionFolder/.env (and the file's own dir .env).
	if isUTF8 && textBuf.Len() > 0 {
		secrets := collectDotEnvSecrets(sessionFolder, filepath.Dir(real))
		if len(secrets) > 0 {
			content := string(textBuf.Bytes())
			for _, sec := range secrets {
				if strings.Contains(content, sec) {
					return Inspection{}, errs.New("secret_leak",
						"file contains a secret value from .env",
						"redact credentials from the file before sharing")
				}
			}
		}
	}

	name := sanitizeFilename(filepath.Base(abs))
	ext := strings.ToLower(filepath.Ext(name))
	sniffed := detectMediaType(head, ext, isUTF8)

	tier, warn := classifyTier(ext, sniffed, isUTF8)

	return Inspection{
		SourcePath: real,
		Name:       name,
		Size:       st.Size(),
		SHA256:     sumHex,
		MediaType:  sniffed,
		Tier:       tier,
		Warning:    warn,
		IsUTF8Text: isUTF8,
	}, nil
}

func (p *PolicyInspector) blockedPath(absPath string) string {
	clean := filepath.Clean(absPath)
	base := strings.ToLower(filepath.Base(clean))
	ext := strings.ToLower(filepath.Ext(base))

	if blockedBasenames[base] {
		return "refused to share credential or hub state file " + filepath.Base(clean)
	}
	if strings.HasPrefix(base, ".env.") && !allowedEnvTemplates[base] {
		return "refused to share environment file " + filepath.Base(clean)
	}
	if strings.HasPrefix(base, "service-account") && ext == ".json" {
		return "refused to share service account credentials " + filepath.Base(clean)
	}
	if blockedExts[ext] {
		return "refused to share key/certificate file " + filepath.Base(clean)
	}

	// Check protected directories: ~/.ostio/hub, ~/.ssh, ~/.aws, ~/.gnupg.
	if p.HubDir != "" && pathUnderDir(p.HubDir, clean) {
		return "refused to share files inside Ostio hub directory"
	}
	if p.HomeDir != "" {
		for _, sub := range []string{".ssh", ".aws", ".gnupg", "." + disk.OldName} {
			if pathUnderDir(filepath.Join(p.HomeDir, sub), clean) {
				return "refused to share files inside ~/" + sub
			}
		}
	}
	return ""
}

func pathUnderDir(dir, target string) bool {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	if realDir, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = realDir
	}
	absDir = filepath.Clean(absDir)
	t := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		absDir = strings.ToLower(absDir)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(absDir, t)
	if err != nil || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isLikelyUTF8Text(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	// Reject NUL bytes (binary indicator).
	return bytes.IndexByte(b, 0) < 0
}

func detectMediaType(head []byte, ext string, isUTF8 bool) string {
	// SVG is always treated as plain text so it is never rendered inline with active scripts.
	if ext == ".svg" && isUTF8 {
		return "text/plain; charset=utf-8"
	}
	if len(head) == 0 {
		return "text/plain; charset=utf-8"
	}
	// Explicit binary magic checks before http.DetectContentType.
	switch {
	case bytes.HasPrefix(head, []byte{'M', 'Z'}):
		return "application/vnd.microsoft.portable-executable"
	case bytes.HasPrefix(head, []byte{0x7f, 'E', 'L', 'F'}):
		return "application/x-elf"
	case bytes.HasPrefix(head, []byte{0xCF, 0xFA, 0xED, 0xFE}), bytes.HasPrefix(head, []byte{0xFE, 0xED, 0xFA, 0xCF}):
		return "application/x-mach-binary"
	case bytes.HasPrefix(head, []byte{'P', 'K', 0x03, 0x04}):
		return "application/zip"
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		return "application/gzip"
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "application/pdf"
	case bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		return "image/png"
	case bytes.HasPrefix(head, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "image/gif"
	case len(head) >= 12 && bytes.HasPrefix(head, []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "image/webp"
	}
	ct := http.DetectContentType(head)
	if isUTF8 && strings.HasPrefix(ct, "text/") {
		return "text/plain; charset=utf-8"
	}
	return ct
}

func classifyTier(ext, sniffed string, isUTF8 bool) (Tier, string) {
	// Check if extension claims safe passive media: magic MUST match!
	if wantMIME, isMedia := passiveMediaExts[ext]; isMedia {
		if sniffed == wantMIME {
			return TierStandard, ""
		}
		return TierWarning, fmt.Sprintf("extension %s does not match detected content (%s)", ext, sniffed)
	}
	// Scripts, executables, archives, and databases always get TierWarning.
	if scriptOrBinaryExts[ext] {
		return TierWarning, "executable, script, or archive (" + sniffed + ") — inspect before opening or running"
	}
	// Sniffed binary/executable/archive even with another extension.
	switch sniffed {
	case "application/vnd.microsoft.portable-executable", "application/x-elf", "application/x-mach-binary":
		return TierWarning, "executable binary (" + sniffed + ") — inspect carefully before running"
	case "application/zip", "application/gzip", "application/octet-stream":
		if !isUTF8 {
			return TierWarning, "unscanned binary or archive (" + sniffed + ") — inspect before opening"
		}
	}
	if isUTF8 {
		return TierStandard, ""
	}
	return TierWarning, "binary file (" + sniffed + ") cannot be text-scanned for secrets"
}

func collectDotEnvSecrets(dirs ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		f, err := os.Open(filepath.Join(dir, ".env"))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			_, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			val = strings.TrimSpace(val)
			if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
				val = val[1 : len(val)-1]
			}
			if len(val) >= minSecretLen && !seen[val] {
				seen[val] = true
				out = append(out, val)
			}
		}
		f.Close()
	}
	return out
}

func sanitizeFilename(name string) string {
	// Handle both Unix and Windows path separators regardless of host OS.
	s := strings.ReplaceAll(name, `\`, "/")
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	var b strings.Builder
	for _, r := range s {
		if r == 0 || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			continue
		}
		b.WriteRune(r)
	}
	s = strings.TrimSpace(b.String())
	// Strip leading dots/spaces to avoid dotfiles (.bashrc) or ".." traversal.
	s = strings.TrimLeft(s, ". ")
	s = strings.TrimRight(s, ". ")
	if s == "" || s == "." || s == ".." {
		return "file"
	}
	runes := []rune(s)
	if len(runes) > 120 {
		ext := filepath.Ext(s)
		extRunes := []rune(ext)
		if len(extRunes) > 0 && len(extRunes) < 20 {
			s = string(runes[:120-len(extRunes)]) + ext
		} else {
			s = string(runes[:120])
		}
	}
	return s
}
