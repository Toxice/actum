package ostiofile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
)

// Approval is a person's approval of one project as it was: the digest, every file's hash and permissions, and
// the canonical Ostiofile text, so a later change can be shown field by field.
type Approval struct {
	ProjectID  string              `json:"project_id"`
	Name       string              `json:"name"`
	Root       string              `json:"root"`
	Path       string              `json:"ostiofile_path"`
	Digest     string              `json:"digest"`
	FileHashes map[string]string   `json:"file_hashes"`
	FilePerms  map[string][]string `json:"file_perms,omitempty"`
	Snapshot   string              `json:"approved_snapshot"`
	ApprovedAt time.Time           `json:"approved_at"`
}

// Store keeps approvals by project_id.
type Store interface {
	Get(projectID string) (Approval, bool, *errs.Error)
	Put(a Approval) *errs.Error
}

// FileStore is the Store in dir/projects.json: 0600, written whole with disk.Replace under projects.lock, so the
// hub and commands may write at once. Other projects' records are kept as they were.
type FileStore struct{ dir string }

// NewFileStore keeps approvals in dir, normally peers.Dir().
func NewFileStore(dir string) *FileStore { return &FileStore{dir: dir} }

// Get is the approval of projectID, read afresh; false when there is none.
func (s *FileStore) Get(projectID string) (Approval, bool, *errs.Error) {
	if projectID == "" {
		return Approval{}, false, errs.New("validation_error", "project_id cannot be empty", "pass a valid project ID")
	}
	raw, e := s.readAll()
	if e != nil {
		return Approval{}, false, e
	}
	b, ok := raw[projectID]
	if !ok {
		return Approval{}, false, nil
	}
	var a Approval
	if err := json.Unmarshal(b, &a); err != nil {
		return Approval{}, false, errs.New("bad_state", "projects.json entry for "+projectID+" is corrupt: "+err.Error(),
			"fix or remove "+filepath.Join(s.dir, "projects.json")+" and re-approve")
	}
	return a, true, nil
}

// Put adds a, or replaces the approval of its project.
func (s *FileStore) Put(a Approval) *errs.Error {
	if a.ProjectID == "" {
		return errs.New("validation_error", "approval is missing project_id", "load a valid Manifest before approving")
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return errs.New("internal_error", "cannot create "+s.dir+": "+err.Error(), "check folder permissions")
	}
	lock, err := os.OpenFile(filepath.Join(s.dir, "projects.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return errs.New("internal_error", "cannot open projects.lock: "+err.Error(), "check folder permissions")
	}
	defer lock.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		ok, err := disk.TryLock(lock)
		if err != nil {
			return errs.New("internal_error", "cannot lock projects.lock: "+err.Error(), "check folder permissions")
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return errs.New("internal_error", "projects.json is locked by another process", "wait a moment and try again")
		}
	}
	defer disk.Unlock(lock)

	raw, e := s.readAll()
	if e != nil {
		return e
	}
	enc, err := json.Marshal(a)
	if err != nil {
		return errs.New("internal_error", "cannot encode approval: "+err.Error(), "try again")
	}
	raw[a.ProjectID] = enc
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return errs.New("internal_error", "cannot encode projects.json: "+err.Error(), "try again")
	}
	out = append(out, '\n')
	if err := disk.Replace(filepath.Join(s.dir, "projects.json"), out, 0o600); err != nil {
		return errs.New("internal_error", "cannot write projects.json: "+err.Error(), "check disk space and folder permissions")
	}
	return nil
}

// readAll reads projects.json as raw per-project JSON blobs so other projects' unknown fields survive untouched.
func (s *FileStore) readAll() (map[string]json.RawMessage, *errs.Error) {
	p := filepath.Join(s.dir, "projects.json")
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, errs.New("internal_error", "cannot read "+p+": "+err.Error(), "check file permissions")
	}
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, errs.New("bad_state", p+" is not valid JSON: "+err.Error(),
			"fix or remove "+p+" and re-approve your projects")
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	return raw, nil
}

// FindByDir returns the approved project whose canonical Root equals or contains dir (longest matching root wins).
func (s *FileStore) FindByDir(dir string) (Approval, bool, *errs.Error) {
	if dir == "" {
		return Approval{}, false, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Approval{}, false, nil
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	abs = filepath.Clean(abs)

	raw, e := s.readAll()
	if e != nil {
		return Approval{}, false, e
	}
	var best Approval
	bestLen := -1
	for _, b := range raw {
		var a Approval
		if json.Unmarshal(b, &a) != nil || a.Root == "" {
			continue
		}
		if dirInsideRoot(a.Root, abs) && len(a.Root) > bestLen {
			best = a
			bestLen = len(a.Root)
		}
	}
	return best, bestLen >= 0, nil
}

func dirInsideRoot(root, dir string) bool {
	root = filepath.Clean(root)
	dir = filepath.Clean(dir)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		dir = strings.ToLower(dir)
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
