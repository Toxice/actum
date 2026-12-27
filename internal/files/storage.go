package files

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/errs"
)

// StorageProfile configures one local Shared Space backend stored in ~/.actum/hub/storage.json (0600).
// Credentials never live in Git or Actumfile.
type StorageProfile struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // "github" | "s3"
	Default bool   `json:"default,omitempty"`

	// GitHub Releases backend
	Repo    string `json:"repo,omitempty"`    // "owner/repo"
	Tag     string `json:"tag,omitempty"`     // default "actum-drops"
	Private bool   `json:"private,omitempty"` // true = private repo; false = public encrypted-only drop repo
	Token   string `json:"token,omitempty"`   // never serialized in Redacted()

	// S3-compatible backend (Cloudflare R2 / AWS S3 / MinIO)
	Endpoint  string `json:"endpoint,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Region    string `json:"region,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
}

// Redacted returns a copy safe for display in CLI, TUI, and browser UI (all tokens/keys cleared).
func (p StorageProfile) Redacted() StorageProfile {
	p.Token = ""
	p.AccessKey = ""
	p.SecretKey = ""
	return p
}

type storageFile struct {
	Profiles []StorageProfile `json:"profiles"`
}

// StorageStore persists local Shared Space profiles in dir/storage.json (0600, disk.Replace, storage.lock).
type StorageStore struct{ dir string }

// NewStorageStore stores profiles in dir, normally peers.Dir().
func NewStorageStore(dir string) *StorageStore { return &StorageStore{dir: dir} }

func (s *StorageStore) readAll() ([]StorageProfile, *errs.Error) {
	p := filepath.Join(s.dir, "storage.json")
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errs.New("internal_error", "cannot read "+p+": "+err.Error(), "check file permissions")
	}
	var sf storageFile
	if err := json.Unmarshal(b, &sf); err != nil {
		return nil, errs.New("bad_state", p+" is not valid JSON: "+err.Error(), "repair or remove "+p+" and reconfigure with actum storage add")
	}
	slices.SortFunc(sf.Profiles, func(a, b StorageProfile) int { return strings.Compare(a.Name, b.Name) })
	return sf.Profiles, nil
}

// List returns all configured profiles sorted by name.
func (s *StorageStore) List() ([]StorageProfile, *errs.Error) { return s.readAll() }

// Get returns the profile named name, or false if not found.
func (s *StorageStore) Get(name string) (StorageProfile, bool, *errs.Error) {
	list, e := s.readAll()
	if e != nil {
		return StorageProfile{}, false, e
	}
	for _, p := range list {
		if p.Name == name {
			return p, true, nil
		}
	}
	return StorageProfile{}, false, nil
}

// Default returns the default storage profile (or the single profile if only one exists).
func (s *StorageStore) Default() (StorageProfile, bool, *errs.Error) {
	list, e := s.readAll()
	if e != nil {
		return StorageProfile{}, false, e
	}
	for _, p := range list {
		if p.Default {
			return p, true, nil
		}
	}
	if len(list) == 1 {
		return list[0], true, nil
	}
	return StorageProfile{}, false, nil
}

func (s *StorageStore) change(fn func(list []StorageProfile) ([]StorageProfile, *errs.Error)) *errs.Error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return errs.New("internal_error", "cannot create "+s.dir+": "+err.Error(), "check folder permissions")
	}
	lock, err := os.OpenFile(filepath.Join(s.dir, "storage.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return errs.New("internal_error", "cannot open storage.lock: "+err.Error(), "check folder permissions")
	}
	defer lock.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		ok, err := disk.TryLock(lock)
		if err != nil {
			return errs.New("internal_error", "cannot lock storage.lock: "+err.Error(), "check folder permissions")
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return errs.New("internal_error", "storage.json is locked by another process", "wait and try again")
		}
	}
	defer disk.Unlock(lock)

	list, e := s.readAll()
	if e != nil {
		return e
	}
	next, e := fn(list)
	if e != nil {
		return e
	}
	slices.SortFunc(next, func(a, b StorageProfile) int { return strings.Compare(a.Name, b.Name) })
	out, err := json.MarshalIndent(storageFile{Profiles: next}, "", "  ")
	if err != nil {
		return errs.New("internal_error", err.Error(), "")
	}
	out = append(out, '\n')
	if err := disk.Replace(filepath.Join(s.dir, "storage.json"), out, 0o600); err != nil {
		return errs.New("internal_error", "cannot write storage.json: "+err.Error(), "check disk space")
	}
	return nil
}

// Put adds or replaces p in storage.json. If p.Default is true, other profiles have Default cleared.
func (s *StorageStore) Put(p StorageProfile) *errs.Error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || !errs.Snake.MatchString(p.Name) {
		return errs.New("bad_name", "storage profile name must be snake_case", `use lowercase letters, digits and underscores, e.g. "team_github"`)
	}
	if p.Kind != "github" && p.Kind != "s3" {
		return errs.New("validation_error", "unsupported storage kind "+p.Kind, `use "github" or "s3"`)
	}
	if p.Kind == "github" && !validOwnerRepo(p.Repo) {
		return errs.New("validation_error", "GitHub repo must be owner/name", `pass --repo owner/repo`)
	}
	if p.Kind == "s3" && (strings.TrimSpace(p.Endpoint) == "" || strings.TrimSpace(p.Bucket) == "") {
		return errs.New("validation_error", "S3 profile requires endpoint and bucket", `pass --endpoint https://... --bucket <name>`)
	}

	return s.change(func(list []StorageProfile) ([]StorageProfile, *errs.Error) {
		out := make([]StorageProfile, 0, len(list)+1)
		replaced := false
		for _, cur := range list {
			if p.Default {
				cur.Default = false
			}
			if cur.Name == p.Name {
				out = append(out, p)
				replaced = true
			} else {
				out = append(out, cur)
			}
		}
		if !replaced {
			out = append(out, p)
		}
		return out, nil
	})
}

// Delete removes the profile named name.
func (s *StorageStore) Delete(name string) *errs.Error {
	return s.change(func(list []StorageProfile) ([]StorageProfile, *errs.Error) {
		i := slices.IndexFunc(list, func(p StorageProfile) bool { return p.Name == name })
		if i < 0 {
			return nil, errs.New("not_found", "no storage profile named "+name, "run actum storage list to see configured profiles")
		}
		return slices.Delete(list, i, i+1), nil
	})
}

// OpenBlobStore constructs a concrete BlobStore from p.
func OpenBlobStore(p StorageProfile) (BlobStore, *errs.Error) {
	switch p.Kind {
	case "github":
		return NewGitHubStore(GitHubConfig{
			Name:    p.Name,
			Repo:    p.Repo,
			Tag:     p.Tag,
			Private: p.Private,
			Token:   p.Token,
		})
	case "s3":
		return NewS3Store(S3Config{
			Name:      p.Name,
			Endpoint:  p.Endpoint,
			Bucket:    p.Bucket,
			Region:    p.Region,
			Prefix:    p.Prefix,
			AccessKey: p.AccessKey,
			SecretKey: p.SecretKey,
		})
	default:
		return nil, errs.New("validation_error", "unsupported storage kind "+p.Kind, `use "github" or "s3"`)
	}
}
