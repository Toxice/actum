package files

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

const (
	defaultGitHubAPI    = "https://api.github.com"
	defaultGitHubUpload = "https://uploads.github.com"
	defaultDropTag      = "ostio-drops"
)

var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func validOwnerRepo(s string) bool {
	owner, name, ok := strings.Cut(strings.TrimSpace(s), "/")
	return ok && owner != "" && name != "" && !strings.Contains(name, "/") &&
		repoNameRe.MatchString(owner) && repoNameRe.MatchString(name)
}

// GitHubConfig configures a GitHubStore backed by GitHub Releases assets.
type GitHubConfig struct {
	Name       string
	Repo       string // "owner/repo" (may be empty if only calling CreateRepo)
	Tag        string // default "ostio-drops"
	Private    bool
	Token      string
	APIBase    string // default https://api.github.com
	UploadBase string // default https://uploads.github.com
	HTTPClient *http.Client
}

// GitHubStore implements BlobStore over GitHub Releases assets, plus repo onboarding helpers.
type GitHubStore struct {
	cfg        GitHubConfig
	apiBase    string
	uploadBase string
	http       *http.Client

	mu        sync.Mutex
	releaseID int64
}

// NewGitHubStore validates cfg and returns a GitHubStore.
func NewGitHubStore(cfg GitHubConfig) (*GitHubStore, *errs.Error) {
	if cfg.Repo != "" && !validOwnerRepo(cfg.Repo) {
		return nil, errs.New("validation_error", "GitHub repo "+cfg.Repo+" must be owner/repo", `use format "owner/repo"`)
	}
	if cfg.Tag == "" {
		cfg.Tag = defaultDropTag
	}
	if cfg.Name == "" {
		cfg.Name = "github"
	}
	apiBase := strings.TrimRight(cfg.APIBase, "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPI
	}
	uploadBase := strings.TrimRight(cfg.UploadBase, "/")
	if uploadBase == "" {
		uploadBase = defaultGitHubUpload
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	return &GitHubStore{
		cfg:        cfg,
		apiBase:    apiBase,
		uploadBase: uploadBase,
		http:       hc,
	}, nil
}

func (g *GitHubStore) Name() string { return g.cfg.Name }
func (g *GitHubStore) Kind() string { return "github" }

func (g *GitHubStore) setHeaders(req *http.Request, accept string) {
	req.Header.Set("User-Agent", "ostio-file-sharing/1")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if g.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.cfg.Token)
	}
}

func (g *GitHubStore) scrubErr(err error) string {
	s := err.Error()
	if g.cfg.Token != "" {
		s = strings.ReplaceAll(s, g.cfg.Token, "***")
	}
	return s
}

// CreateRepo creates a new GitHub repository for the authenticated user (private by default)
// and updates g's target repo to the newly created "owner/name".
func (g *GitHubStore) CreateRepo(ctx context.Context, name string, private bool) (string, *errs.Error) {
	name = strings.TrimSpace(name)
	if name == "" || !repoNameRe.MatchString(name) {
		return "", errs.New("bad_name", "invalid repository name "+name, "use letters, digits, -, _, or .")
	}
	if g.cfg.Token == "" {
		return "", errs.New("unauthorized", "GitHub authentication token is required to create a repository",
			"sign in with `gh auth login` or provide a GitHub token")
	}
	body, _ := json.Marshal(map[string]any{
		"name":        name,
		"description": "Ostio end-to-end encrypted file drops",
		"private":     private,
		"auto_init":   true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.apiBase+"/user/repos", bytes.NewReader(body))
	if err != nil {
		return "", errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.http.Do(req)
	if err != nil {
		return "", errs.New("network_error", "cannot reach GitHub API: "+g.scrubErr(err), "check your network connection")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusCreated {
		return "", ghAPIError(resp.StatusCode, raw, "create repository "+name)
	}
	var out struct {
		FullName string `json:"full_name"`
	}
	if json.Unmarshal(raw, &out) != nil || !validOwnerRepo(out.FullName) {
		return "", errs.New("bad_response", "GitHub returned malformed repo metadata", "try again")
	}
	g.mu.Lock()
	g.cfg.Repo = out.FullName
	g.cfg.Private = private
	g.releaseID = 0
	g.mu.Unlock()
	return out.FullName, nil
}

// AddCollaborator invites username as a pull collaborator on g's configured repository.
func (g *GitHubStore) AddCollaborator(ctx context.Context, username string) *errs.Error {
	username = strings.TrimSpace(username)
	if username == "" || !repoNameRe.MatchString(username) {
		return errs.New("bad_name", "invalid GitHub username "+username, "enter a valid GitHub username")
	}
	if !validOwnerRepo(g.cfg.Repo) || g.cfg.Token == "" {
		return errs.New("validation_error", "repository and GitHub token are required", "configure a GitHub repo first")
	}
	body, _ := json.Marshal(map[string]string{"permission": "pull"})
	endpoint := g.apiBase + "/repos/" + g.cfg.Repo + "/collaborators/" + url.PathEscape(username)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		return errs.New("network_error", "cannot reach GitHub API: "+g.scrubErr(err), "check your network connection")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return ghAPIError(resp.StatusCode, raw, "add collaborator "+username)
	}
	return nil
}

// VerifyAccess checks that g's configured repo is reachable with the provided credentials.
func (g *GitHubStore) VerifyAccess(ctx context.Context) *errs.Error {
	if !validOwnerRepo(g.cfg.Repo) {
		return errs.New("validation_error", "GitHub repo is not set", `pass --repo owner/repo`)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.apiBase+"/repos/"+g.cfg.Repo, nil)
	if err != nil {
		return errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/vnd.github+json")
	resp, err := g.http.Do(req)
	if err != nil {
		return errs.New("network_error", "cannot reach GitHub API: "+g.scrubErr(err), "check your network connection")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode != http.StatusOK {
		return ghAPIError(resp.StatusCode, raw, "access repository "+g.cfg.Repo)
	}
	return nil
}

func (g *GitHubStore) ensureRelease(ctx context.Context) (int64, *errs.Error) {
	g.mu.Lock()
	if g.releaseID > 0 {
		id := g.releaseID
		g.mu.Unlock()
		return id, nil
	}
	repo := g.cfg.Repo
	tag := g.cfg.Tag
	g.mu.Unlock()

	if !validOwnerRepo(repo) {
		return 0, errs.New("validation_error", "GitHub repo is not set", "select an existing repo or create one first")
	}

	// 1. Check whether rolling release already exists.
	getURL := g.apiBase + "/repos/" + repo + "/releases/tags/" + url.PathEscape(tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, getURL, nil)
	if err != nil {
		return 0, errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/vnd.github+json")
	resp, err := g.http.Do(req)
	if err != nil {
		return 0, errs.New("network_error", "cannot reach GitHub API: "+g.scrubErr(err), "check your network connection")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()

	var rel struct {
		ID int64 `json:"id"`
	}
	if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &rel) == nil && rel.ID > 0 {
		g.mu.Lock()
		g.releaseID = rel.ID
		g.mu.Unlock()
		return rel.ID, nil
	}
	if resp.StatusCode != http.StatusNotFound {
		return 0, ghAPIError(resp.StatusCode, raw, "look up release "+tag)
	}

	// 2. Create the rolling drop release.
	createBody, _ := json.Marshal(map[string]any{
		"tag_name": tag,
		"name":     "Ostio Encrypted Drops",
		"body":     "Rolling container for Ostio end-to-end encrypted file transfer chunks.",
		"draft":    false,
	})
	cReq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.apiBase+"/repos/"+repo+"/releases", bytes.NewReader(createBody))
	if err != nil {
		return 0, errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(cReq, "application/vnd.github+json")
	cReq.Header.Set("Content-Type", "application/json")
	cResp, err := g.http.Do(cReq)
	if err != nil {
		return 0, errs.New("network_error", "cannot reach GitHub API: "+g.scrubErr(err), "check your network connection")
	}
	cRaw, _ := io.ReadAll(io.LimitReader(cResp.Body, 64<<10))
	cResp.Body.Close()
	if cResp.StatusCode != http.StatusCreated {
		return 0, ghAPIError(cResp.StatusCode, cRaw, "create release "+tag)
	}
	if json.Unmarshal(cRaw, &rel) != nil || rel.ID <= 0 {
		return 0, errs.New("bad_response", "GitHub returned invalid release id", "try again")
	}
	g.mu.Lock()
	g.releaseID = rel.ID
	g.mu.Unlock()
	return rel.ID, nil
}

// PutChunk uploads ciphertext as a GitHub Release asset `<transferID>-part-<000>.enc`.
func (g *GitHubStore) PutChunk(ctx context.Context, transferID string, index int, ciphertext []byte) (string, *errs.Error) {
	relID, e := g.ensureRelease(ctx)
	if e != nil {
		return "", e
	}
	assetName := fmt.Sprintf("%s-part-%03d.enc", transferID, index)
	upURL := fmt.Sprintf("%s/repos/%s/releases/%d/assets?name=%s", g.uploadBase, g.cfg.Repo, relID, url.QueryEscape(assetName))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upURL, bytes.NewReader(ciphertext))
	if err != nil {
		return "", errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = int64(len(ciphertext))

	resp, err := g.http.Do(req)
	if err != nil {
		return "", errs.New("network_error", "GitHub chunk upload failed: "+g.scrubErr(err), "check network and try again")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusCreated {
		return "", ghAPIError(resp.StatusCode, raw, "upload chunk "+assetName)
	}
	var out struct {
		URL                string `json:"url"`
		BrowserDownloadURL string `json:"browser_download_url"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return "", errs.New("bad_response", "GitHub returned malformed asset response", "try again")
	}
	// Public encrypted-only repos return browser_download_url so teammates need zero GitHub auth!
	if !g.cfg.Private && out.BrowserDownloadURL != "" {
		return out.BrowserDownloadURL, nil
	}
	if out.URL != "" {
		return out.URL, nil
	}
	return out.BrowserDownloadURL, nil
}

// GetChunk downloads ciphertext from a GitHub Release asset URL (private API URL or public download URL).
func (g *GitHubStore) GetChunk(ctx context.Context, refURL string) ([]byte, *errs.Error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, refURL, nil)
	if err != nil {
		return nil, errs.New("validation_error", "invalid asset URL: "+g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/octet-stream")
	resp, err := g.http.Do(req)
	if err != nil {
		return nil, errs.New("network_error", "GitHub chunk download failed: "+g.scrubErr(err), "check network and try again")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
		return nil, ghAPIError(resp.StatusCode, raw, "download chunk")
	}
	// Cap single chunk read at BlobChunkSize + 1 MiB overhead.
	data, err := io.ReadAll(io.LimitReader(resp.Body, BlobChunkSize+(1<<20)+1))
	if err != nil {
		return nil, errs.New("network_error", "interrupted reading chunk: "+g.scrubErr(err), "try again")
	}
	if int64(len(data)) > BlobChunkSize+(1<<20) {
		return nil, errs.New("too_large", "downloaded chunk exceeded maximum chunk size", "refuse corrupted asset")
	}
	return data, nil
}

// DeleteTransfer removes all release assets belonging to transferID.
func (g *GitHubStore) DeleteTransfer(ctx context.Context, transferID string) *errs.Error {
	relID, e := g.ensureRelease(ctx)
	if e != nil {
		return e
	}
	listURL := fmt.Sprintf("%s/repos/%s/releases/%d/assets?per_page=100", g.apiBase, g.cfg.Repo, relID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return errs.New("internal_error", g.scrubErr(err), "")
	}
	g.setHeaders(req, "application/vnd.github+json")
	resp, err := g.http.Do(req)
	if err != nil {
		return errs.New("network_error", g.scrubErr(err), "check network")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ghAPIError(resp.StatusCode, raw, "list release assets")
	}
	var assets []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &assets) != nil {
		return nil
	}
	prefix := transferID + "-part-"
	for _, a := range assets {
		if !strings.HasPrefix(a.Name, prefix) {
			continue
		}
		delURL := fmt.Sprintf("%s/repos/%s/releases/assets/%d", g.apiBase, g.cfg.Repo, a.ID)
		dReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, delURL, nil)
		if err != nil {
			continue
		}
		g.setHeaders(dReq, "application/vnd.github+json")
		if dResp, err := g.http.Do(dReq); err == nil {
			io.Copy(io.Discard, dResp.Body)
			dResp.Body.Close()
		}
	}
	return nil
}

func ghAPIError(status int, body []byte, action string) *errs.Error {
	var parsed struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &parsed)
	msg := fmt.Sprintf("GitHub refused to %s (HTTP %d)", action, status)
	if parsed.Message != "" {
		msg += ": " + parsed.Message
	}
	code := "github_error"
	fix := "verify your GitHub repository permissions and token"
	switch status {
	case http.StatusUnauthorized:
		code = "unauthorized"
		fix = "run `gh auth login` or update your GitHub token in ostio storage"
	case http.StatusForbidden:
		code = "forbidden"
		fix = "ensure your GitHub token has Contents (and Administration for repo creation) access"
	case http.StatusNotFound:
		code = "not_found"
		fix = "check that the repository exists and your account has access to it"
	case http.StatusUnprocessableEntity:
		code = "validation_error"
		fix = "choose a different repository name or check the existing repo"
	}
	return &errs.Error{Code: code, Message: msg, Fix: fix, Status: status}
}

// DetectGHCLIToken returns the signed-in GitHub CLI token when `gh` is installed and authenticated.
func DetectGHCLIToken(ctx context.Context) (string, bool) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", false
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "gh", "auth", "token").Output()
	if err != nil {
		return "", false
	}
	tok := strings.TrimSpace(string(out))
	return tok, tok != ""
}

// DetectGitHubRemote inspects dir (walking up to find .git/config) for a GitHub origin URL
// and returns "owner/repo" if found.
func DetectGitHubRemote(dir string) (string, bool) {
	cur, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		cfgPath := filepath.Join(cur, ".git", "config")
		if b, err := os.ReadFile(cfgPath); err == nil {
			if repo, ok := parseGitHubOriginFromConfig(string(b)); ok {
				return repo, true
			}
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

func parseGitHubOriginFromConfig(cfg string) (string, bool) {
	inOrigin := false
	sc := bufio.NewScanner(strings.NewReader(cfg))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inOrigin = strings.EqualFold(line, `[remote "origin"]`)
			continue
		}
		if !inOrigin {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.ToLower(strings.TrimSpace(k)) != "url" {
			continue
		}
		return extractGitHubOwnerRepo(strings.TrimSpace(v))
	}
	return "", false
}

func extractGitHubOwnerRepo(raw string) (string, bool) {
	// SSH form: git@github.com:owner/repo.git
	if rest, ok := strings.CutPrefix(raw, "git@github.com:"); ok {
		rest = strings.TrimSuffix(rest, ".git")
		rest = strings.Trim(rest, "/")
		if validOwnerRepo(rest) {
			return rest, true
		}
	}
	// HTTPS / ssh:// form
	if u, err := url.Parse(raw); err == nil && strings.EqualFold(u.Hostname(), "github.com") {
		p := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
		if validOwnerRepo(p) {
			return p, true
		}
	}
	return "", false
}
