package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/files"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/seal"
)

// PendingFile summarizes one inspected file awaiting sender human transport choice.
type PendingFile struct {
	Name      string     `json:"name"`
	Size      int64      `json:"size"`
	SHA256    string     `json:"sha256"`
	MediaType string     `json:"media_type"`
	Tier      files.Tier `json:"tier"`
	Warning   string     `json:"warning,omitempty"`
}

// PendingSend represents a remote file send waiting for the sender human to choose
// native Ostio transfer vs. GitHub repo (existing or newly created) vs. S3, or cancel.
type PendingSend struct {
	ID            string        `json:"id"`
	From          string        `json:"from"`
	To            string        `json:"to"`
	Person        string        `json:"person"`
	Text          string        `json:"text"`
	Files         []PendingFile `json:"files"`
	CanNative     bool          `json:"can_native"`
	HasWarning    bool          `json:"has_warning"`
	PreferredVia  string        `json:"preferred_via,omitempty"`
	SuggestedRepo string        `json:"suggested_repo,omitempty"`
	HasGHCLI      bool          `json:"has_gh_cli"`
	CreatedAt     time.Time     `json:"created_at"`
}

// SendChoice is the sender human's decision on a PendingSend.
type SendChoice struct {
	Mode         string `json:"mode"` // "native" | "github" | "s3" | "cancel"
	Profile      string `json:"profile,omitempty"`
	Repo         string `json:"repo,omitempty"`
	CreateRepo   bool   `json:"create_repo,omitempty"`
	Private      bool   `json:"private,omitempty"`
	Token        string `json:"token,omitempty"`
	Collaborator string `json:"collaborator,omitempty"`
	Remember     bool   `json:"remember,omitempty"`
}

// StorageOverview is returned by GET /api/storage (all credentials redacted).
type StorageOverview struct {
	Profiles      []files.StorageProfile `json:"profiles"`
	HasGHCLI      bool                   `json:"has_gh_cli"`
	SuggestedRepo string                 `json:"suggested_repo,omitempty"`
}

// StorageAddRequest adds or creates a Shared Space profile in ~/.ostio/hub/storage.json.
type StorageAddRequest struct {
	Profile      files.StorageProfile `json:"profile"`
	CreateRepo   bool                 `json:"create_repo,omitempty"`
	Collaborator string               `json:"collaborator,omitempty"`
	Verify       bool                 `json:"verify,omitempty"`
}

type pendingSendEntry struct {
	view        PendingSend
	fromID      string
	inspections []files.Inspection
}

type rememberedChoice struct {
	Mode    string
	Profile string
}

type fileGrant struct {
	Project string `json:"project"`
	Person  string `json:"person"`
}

type fileChunkRequest struct {
	Op         string `json:"op"`
	TransferID string `json:"transfer_id"`
	Index      int    `json:"index"`
}

type fileChunkReply struct {
	TransferID string `json:"transfer_id"`
	Index      int    `json:"index"`
	DataB64    string `json:"data_b64"`
}

// SetBlobStoreFactory injects a custom BlobStore factory (for tests).
func (h *Hub) SetBlobStoreFactory(fn func(files.StorageProfile) (files.BlobStore, *errs.Error)) {
	h.filesMu.Lock()
	h.blobFactory = fn
	h.filesMu.Unlock()
}

func (h *Hub) ensureFiles() (*files.Quarantine, files.Inspector, *files.StorageStore, *errs.Error) {
	h.filesMu.Lock()
	defer h.filesMu.Unlock()

	if h.inspector == nil {
		h.inspector = files.NewPolicyInspector(h.dir)
	}
	if h.storage == nil {
		h.storage = files.NewStorageStore(h.dir)
	}
	if h.quarantine == nil {
		q, e := files.NewQuarantine(files.QuarantineConfig{
			Dir: filepath.Join(h.dir, "quarantine"),
			Now: h.now,
		})
		if e != nil {
			return nil, nil, nil, e
		}
		h.quarantine = q
	}
	if h.pendingSends == nil {
		h.pendingSends = map[string]*pendingSendEntry{}
	}
	if h.remembered == nil {
		h.remembered = map[string]rememberedChoice{}
	}
	if !h.grantsLoaded {
		h.fileGrants = h.loadGrantsLocked()
		h.grantsLoaded = true
	}
	return h.quarantine, h.inspector, h.storage, nil
}

func (h *Hub) grantsPath() string {
	return filepath.Join(h.dir, "quarantine", "grants.json")
}

func (h *Hub) loadGrantsLocked() map[string]fileGrant {
	out := map[string]fileGrant{}
	b, err := os.ReadFile(h.grantsPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

func (h *Hub) recordGrant(transferID, project, person string) *errs.Error {
	h.filesMu.Lock()
	defer h.filesMu.Unlock()
	if !h.grantsLoaded {
		h.fileGrants = h.loadGrantsLocked()
		h.grantsLoaded = true
	}
	h.fileGrants[transferID] = fileGrant{Project: project, Person: person}
	if err := os.MkdirAll(filepath.Dir(h.grantsPath()), 0o700); err != nil {
		return errs.New("internal_error", err.Error(), "check quarantine folder permissions")
	}
	data, err := json.Marshal(h.fileGrants)
	if err != nil {
		return errs.New("internal_error", err.Error(), "")
	}
	if err := disk.Replace(h.grantsPath(), data, 0o600); err != nil {
		return errs.New("internal_error", err.Error(), "check disk space")
	}
	return nil
}

func (h *Hub) grantAllowed(transferID, project, person string) bool {
	h.filesMu.Lock()
	defer h.filesMu.Unlock()
	if !h.grantsLoaded {
		h.fileGrants = h.loadGrantsLocked()
		h.grantsLoaded = true
	}
	g, ok := h.fileGrants[transferID]
	if !ok {
		return false
	}
	return g.Project == project && g.Person == person
}

func (h *Hub) openBlobStore(p files.StorageProfile) (files.BlobStore, *errs.Error) {
	h.filesMu.Lock()
	fn := h.blobFactory
	h.filesMu.Unlock()
	if fn != nil {
		return fn(p)
	}
	return files.OpenBlobStore(p)
}

// files serves sealed POST /files requests from paired peers pulling relay-staged chunks.
func (d *door) files(_ *http.Request, c *sealedCall) sealedReply {
	if !json.Valid(c.body) {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	var req fileChunkRequest
	if err := json.Unmarshal(c.body, &req); err != nil {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	if !d.stillHolds(c) {
		return sayError(http.StatusUnauthorized, "unauthorized")
	}
	if req.Op != "get_chunk" || !parcelID.MatchString(req.TransferID) || req.Index < 0 {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	if !d.grantAllowed(req.TransferID, c.conn.Project, c.conn.Name) {
		return sayError(http.StatusNotFound, "not_found")
	}
	q, _, _, e := d.ensureFiles()
	if e != nil {
		return sayError(http.StatusInternalServerError, "internal_error")
	}
	chunk, e := q.ReadStagedChunk(req.TransferID, req.Index)
	if e != nil {
		if e.Code == "not_found" {
			return sayError(http.StatusNotFound, "not_found")
		}
		return sayError(http.StatusInternalServerError, "internal_error")
	}
	return say(http.StatusOK, fileChunkReply{
		TransferID: req.TransferID,
		Index:      req.Index,
		DataB64:    base64.RawStdEncoding.EncodeToString(chunk),
	})
}

func defaultAttachmentText(ins []files.Inspection) string {
	if len(ins) == 1 {
		return "Sent file: " + ins[0].Name
	}
	names := make([]string, 0, len(ins))
	for _, x := range ins {
		names = append(names, x.Name)
	}
	return fmt.Sprintf("Sent %d files: %s", len(ins), strings.Join(names, ", "))
}

// SendWithFiles sends a message with optional local file paths.
func (h *Hub) SendWithFiles(ctx context.Context, fromID, to, text string, filePaths []string, via string) (Receipt, *errs.Error) {
	if len(filePaths) == 0 {
		return h.talks.Send(fromID, to, text)
	}
	if len(filePaths) > maxAttachments {
		return Receipt{}, errs.New("validation_error", fmt.Sprintf("cannot attach more than %d files in one message", maxAttachments), "send files in smaller batches")
	}

	q, insp, _, e := h.ensureFiles()
	if e != nil {
		return Receipt{}, e
	}
	fromSess, person, far, e := h.talks.validateSendTarget(fromID, to)
	if e != nil {
		return Receipt{}, e
	}

	inspections := make([]files.Inspection, 0, len(filePaths))
	hasWarning := false
	canNative := true
	for _, p := range filePaths {
		ins, e := insp.Inspect(p, fromSess.Folder)
		if e != nil {
			return Receipt{}, e
		}
		if ins.Tier == files.TierWarning {
			hasWarning = true
		}
		if ins.Size > files.MaxRelaySize {
			canNative = false
		}
		inspections = append(inspections, ins)
	}

	if strings.TrimSpace(text) == "" {
		text = defaultAttachmentText(inspections)
	}
	if _, e := cleanText(text); e != nil {
		return Receipt{}, e
	}

	// Same-laptop transfer: zero-copy local quarantine (no transport prompt needed).
	if !far {
		refs := make([]files.FileRef, 0, len(inspections))
		for _, ins := range inspections {
			if ins.Size > files.MaxLocalSize {
				return Receipt{}, errs.New("too_large", fmt.Sprintf("%s exceeds local file limit (%s)", ins.Name, formatBytes(files.MaxLocalSize)), "split the file or share a smaller archive")
			}
			ref, e := q.StageLocal(ins)
			if e != nil {
				return Receipt{}, e
			}
			refs = append(refs, ref)
		}
		// Tier 2 binaries/scripts/archives are always held for explicit human approval.
		return h.talks.sendWithAttachments(fromID, to, text, refs, hasWarning, false)
	}

	// Remote transfer: check remembered Tier 1 preference (Tier 2 ALWAYS prompts!).
	convKey := fromSess.Name + "->" + to
	if !hasWarning {
		h.filesMu.Lock()
		rem, ok := h.remembered[convKey]
		h.filesMu.Unlock()
		if ok {
			if rem.Mode == "native" && canNative {
				return h.executeRemoteSend(ctx, fromID, fromSess.Name, to, person, text, inspections, SendChoice{Mode: "native"})
			}
			if rem.Mode == "github" || rem.Mode == "s3" {
				return h.executeRemoteSend(ctx, fromID, fromSess.Name, to, person, text, inspections, SendChoice{Mode: rem.Mode, Profile: rem.Profile})
			}
		}
	}

	// Hold outbound remote send until the sender human chooses native vs GitHub vs S3.
	pf := make([]PendingFile, 0, len(inspections))
	for _, ins := range inspections {
		pf = append(pf, PendingFile{
			Name:      ins.Name,
			Size:      ins.Size,
			SHA256:    ins.SHA256,
			MediaType: ins.MediaType,
			Tier:      ins.Tier,
			Warning:   ins.Warning,
		})
	}
	suggestedRepo, _ := files.DetectGitHubRemote(fromSess.Folder)
	_, hasGHCLI := files.DetectGHCLIToken(ctx)
	id := token()[:16]
	entry := &pendingSendEntry{
		fromID:      fromID,
		inspections: inspections,
		view: PendingSend{
			ID:            id,
			From:          fromSess.Name,
			To:            to,
			Person:        person,
			Text:          text,
			Files:         pf,
			CanNative:     canNative,
			HasWarning:    hasWarning,
			PreferredVia:  strings.TrimSpace(via),
			SuggestedRepo: suggestedRepo,
			HasGHCLI:      hasGHCLI,
			CreatedAt:     h.now(),
		},
	}

	h.filesMu.Lock()
	h.pendingSends[id] = entry
	h.filesMu.Unlock()

	return Receipt{PendingSend: id, State: "choose_transport"}, nil
}

// ChoosePendingSend executes the sender human's transport choice for a PendingSend.
func (h *Hub) ChoosePendingSend(ctx context.Context, id string, choice SendChoice) (Receipt, *errs.Error) {
	if _, _, _, e := h.ensureFiles(); e != nil {
		return Receipt{}, e
	}
	h.filesMu.Lock()
	entry, ok := h.pendingSends[id]
	if ok {
		delete(h.pendingSends, id)
	}
	h.filesMu.Unlock()
	if !ok {
		return Receipt{}, errs.New("not_found", "no pending file send with this id", "check pending file sends in Ostio")
	}

	mode := strings.ToLower(strings.TrimSpace(choice.Mode))
	if mode == "cancel" {
		return Receipt{State: "cancelled"}, nil
	}

	rec, e := h.executeRemoteSend(ctx, entry.fromID, entry.view.From, entry.view.To, entry.view.Person, entry.view.Text, entry.inspections, choice)
	if e != nil {
		// Restore pending send on recoverable failure so the user can retry with another choice/token.
		h.filesMu.Lock()
		h.pendingSends[id] = entry
		h.filesMu.Unlock()
		return Receipt{}, e
	}

	// Remember only for Tier 1 files when requested.
	if choice.Remember && !entry.view.HasWarning && (mode == "native" || mode == "github" || mode == "s3") {
		h.filesMu.Lock()
		h.remembered[entry.view.From+"->"+entry.view.To] = rememberedChoice{Mode: mode, Profile: choice.Profile}
		h.filesMu.Unlock()
	}
	return rec, nil
}

func (h *Hub) executeRemoteSend(ctx context.Context, fromID, fromName, to, person, text string, inspections []files.Inspection, choice SendChoice) (Receipt, *errs.Error) {
	q, _, st, e := h.ensureFiles()
	if e != nil {
		return Receipt{}, e
	}
	mode := strings.ToLower(strings.TrimSpace(choice.Mode))
	refs := make([]files.FileRef, 0, len(inspections))

	switch mode {
	case "native":
		projectID := h.resolvePeerProject(person)
		for _, ins := range inspections {
			if ins.Size > files.MaxRelaySize {
				return Receipt{}, errs.New("too_large",
					fmt.Sprintf("%s is %s, exceeding native Ostio relay limit (%s)", ins.Name, formatBytes(ins.Size), formatBytes(files.MaxRelaySize)),
					"choose a GitHub repo or S3 Shared Space for files over 25 MiB")
			}
			ref, e := q.StageRelay(ins, files.RelayChunkSize)
			if e != nil {
				return Receipt{}, e
			}
			if e := h.recordGrant(ref.ID, projectID, person); e != nil {
				return Receipt{}, e
			}
			refs = append(refs, ref)
		}

	case "github":
		prof, store, e := h.resolveGitHubForSend(ctx, st, choice)
		if e != nil {
			return Receipt{}, e
		}
		choice.Profile = prof.Name
		for _, ins := range inspections {
			ref, e := q.StageAndUploadBlob(ctx, ins, store, files.BlobChunkSize)
			if e != nil {
				return Receipt{}, e
			}
			refs = append(refs, ref)
		}

	case "s3":
		prof, store, e := h.resolveS3ForSend(st, choice)
		if e != nil {
			return Receipt{}, e
		}
		choice.Profile = prof.Name
		for _, ins := range inspections {
			ref, e := q.StageAndUploadBlob(ctx, ins, store, files.BlobChunkSize)
			if e != nil {
				return Receipt{}, e
			}
			refs = append(refs, ref)
		}

	default:
		return Receipt{}, errs.New("validation_error", "unsupported transport mode "+choice.Mode, `choose "native", "github", "s3", or "cancel"`)
	}

	return h.talks.sendWithAttachments(fromID, to, text, refs, false, true)
}

func (h *Hub) resolvePeerProject(person string) string {
	active := h.activeProjectID()
	if active != "" {
		if _, e := peers.FindProject(h.dir, active, person); e == nil {
			return active
		}
	}
	return ""
}

func sanitizeProfileName(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevUnder := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnder = false
		} else if !prevUnder && b.Len() > 0 {
			b.WriteByte('_')
			prevUnder = true
		}
	}
	s := strings.Trim(b.String(), "_")
	if s == "" || !errs.Snake.MatchString(s) {
		return "github_drops"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "gh_" + s
	}
	return s
}

func (h *Hub) resolveGitHubForSend(ctx context.Context, st *files.StorageStore, choice SendChoice) (files.StorageProfile, files.BlobStore, *errs.Error) {
	tok := strings.TrimSpace(choice.Token)

	// 1. Create a new GitHub repo when requested.
	if choice.CreateRepo {
		if tok == "" {
			tok, _ = files.DetectGHCLIToken(ctx)
		}
		if tok == "" {
			return files.StorageProfile{}, nil, errs.New("auth_required", "GitHub token required to create a repository", "sign in with `gh auth login` or provide a personal access token")
		}
		repoName := strings.TrimSpace(choice.Repo)
		if repoName == "" {
			repoName = "ostio-drops"
		}
		if _, n, ok := strings.Cut(repoName, "/"); ok {
			repoName = n
		}
		tmpStore, e := h.openBlobStore(files.StorageProfile{
			Name:    "github_setup",
			Kind:    "github",
			Private: choice.Private,
			Token:   tok,
		})
		if e != nil {
			return files.StorageProfile{}, nil, e
		}
		gh, ok := tmpStore.(*files.GitHubStore)
		if !ok {
			return files.StorageProfile{}, nil, errs.New("internal_error", "configured GitHub blob store does not support repo creation", "")
		}
		fullRepo, e := gh.CreateRepo(ctx, repoName, choice.Private)
		if e != nil {
			return files.StorageProfile{}, nil, e
		}
		if choice.Private && strings.TrimSpace(choice.Collaborator) != "" {
			if e := gh.AddCollaborator(ctx, choice.Collaborator); e != nil {
				return files.StorageProfile{}, nil, e
			}
		}
		profName := strings.TrimSpace(choice.Profile)
		if profName == "" {
			profName = sanitizeProfileName("github_" + repoName)
		}
		_, hasDef, _ := st.Default()
		prof := files.StorageProfile{
			Name:    profName,
			Kind:    "github",
			Default: !hasDef,
			Repo:    fullRepo,
			Private: choice.Private,
			Token:   tok,
		}
		if e := st.Put(prof); e != nil {
			return files.StorageProfile{}, nil, e
		}
		store, e := h.openBlobStore(prof)
		return prof, store, e
	}

	// 2. Existing profile by name.
	if name := strings.TrimSpace(choice.Profile); name != "" {
		prof, ok, e := st.Get(name)
		if e != nil {
			return files.StorageProfile{}, nil, e
		}
		if !ok || prof.Kind != "github" {
			return files.StorageProfile{}, nil, errs.New("not_found", "no GitHub storage profile named "+name, "add one with ostio storage add github ...")
		}
		if tok != "" {
			prof.Token = tok
		} else if prof.Token == "" {
			prof.Token, _ = files.DetectGHCLIToken(ctx)
		}
		store, e := h.openBlobStore(prof)
		return prof, store, e
	}

	// 3. Existing repo specified directly ("owner/repo").
	if repo := strings.TrimSpace(choice.Repo); repo != "" {
		list, e := st.List()
		if e != nil {
			return files.StorageProfile{}, nil, e
		}
		for _, p := range list {
			if p.Kind == "github" && strings.EqualFold(p.Repo, repo) {
				if tok != "" {
					p.Token = tok
				} else if p.Token == "" {
					p.Token, _ = files.DetectGHCLIToken(ctx)
				}
				store, e := h.openBlobStore(p)
				return p, store, e
			}
		}
		if tok == "" {
			tok, _ = files.DetectGHCLIToken(ctx)
		}
		if tok == "" {
			return files.StorageProfile{}, nil, errs.New("auth_required", "GitHub token required to upload to "+repo, "sign in with `gh auth login` or provide a personal access token")
		}
		_, hasDef, _ := st.Default()
		prof := files.StorageProfile{
			Name:    sanitizeProfileName("github_" + strings.ReplaceAll(repo, "/", "_")),
			Kind:    "github",
			Default: !hasDef,
			Repo:    repo,
			Private: choice.Private,
			Token:   tok,
		}
		store, e := h.openBlobStore(prof)
		if e != nil {
			return files.StorageProfile{}, nil, e
		}
		if gh, ok := store.(*files.GitHubStore); ok {
			if e := gh.VerifyAccess(ctx); e != nil {
				return files.StorageProfile{}, nil, e
			}
		}
		if e := st.Put(prof); e != nil {
			return files.StorageProfile{}, nil, e
		}
		return prof, store, nil
	}

	// 4. Default GitHub profile.
	if prof, ok, e := st.Default(); e != nil {
		return files.StorageProfile{}, nil, e
	} else if ok && prof.Kind == "github" {
		if tok != "" {
			prof.Token = tok
		} else if prof.Token == "" {
			prof.Token, _ = files.DetectGHCLIToken(ctx)
		}
		store, e := h.openBlobStore(prof)
		return prof, store, e
	}
	return files.StorageProfile{}, nil, errs.New("validation_error", "no GitHub repo configured", "specify an existing owner/repo or set create_repo=true to create one")
}

func (h *Hub) resolveS3ForSend(st *files.StorageStore, choice SendChoice) (files.StorageProfile, files.BlobStore, *errs.Error) {
	if name := strings.TrimSpace(choice.Profile); name != "" {
		prof, ok, e := st.Get(name)
		if e != nil {
			return files.StorageProfile{}, nil, e
		}
		if !ok || prof.Kind != "s3" {
			return files.StorageProfile{}, nil, errs.New("not_found", "no S3 storage profile named "+name, "add one with ostio storage add s3 ...")
		}
		store, e := h.openBlobStore(prof)
		return prof, store, e
	}
	if prof, ok, e := st.Default(); e != nil {
		return files.StorageProfile{}, nil, e
	} else if ok && prof.Kind == "s3" {
		store, e := h.openBlobStore(prof)
		return prof, store, e
	}
	return files.StorageProfile{}, nil, errs.New("validation_error", "no S3 storage profile configured", "add one with ostio storage add s3 ...")
}

// relayChunkFetcher pulls chunks from a paired remote peer over sealed POST /files.
type relayChunkFetcher struct {
	hub   *Hub
	reach peers.Reach
}

func (f *relayChunkFetcher) FetchChunk(ctx context.Context, transferID string, index int) ([]byte, *errs.Error) {
	reqBody, err := json.Marshal(fileChunkRequest{
		Op:         "get_chunk",
		TransferID: transferID,
		Index:      index,
	})
	if err != nil {
		return nil, errs.New("internal_error", err.Error(), "")
	}
	reply, sealed, err := f.hub.toSealedPeer(ctx, a2a.NoRedirect, f.reach, "/files", seal.Head{Key: f.reach.SessionKey}, reqBody, 4<<20)
	if err != nil {
		return nil, errs.New("transfer_failed", "cannot reach sender hub for file chunk: "+err.Error(), "check that the sender's hub is online and try approving again")
	}
	if !sealed {
		return nil, errs.New("transfer_failed", fmt.Sprintf("unsealed reply from sender hub (status %d)", reply.Status), "verify peer connection and try again")
	}
	if reply.Status != http.StatusOK {
		return nil, errs.New("transfer_failed", fmt.Sprintf("sender hub refused chunk %d (status %d)", index, reply.Status), "the staged transfer may have expired; ask the sender to resend")
	}
	var got fileChunkReply
	if err := json.Unmarshal(reply.Body, &got); err != nil {
		return nil, errs.New("transfer_failed", "invalid chunk reply from sender hub", "update Ostio on both computers")
	}
	raw, err := base64.RawStdEncoding.DecodeString(got.DataB64)
	if err != nil {
		return nil, errs.New("transfer_failed", "invalid base64 chunk from sender hub", "update Ostio on both computers")
	}
	return raw, nil
}

func (h *Hub) findReachForPerson(person string) (peers.Reach, *errs.Error) {
	if active := h.activeProjectID(); active != "" {
		if r, e := peers.FindProject(h.dir, active, person); e == nil {
			return r, nil
		}
	}
	return peers.Find(h.dir, person)
}

func (h *Hub) resolveBlobStoreForDownload(ctx context.Context, ref files.FileRef) (files.BlobStore, *errs.Error) {
	_, _, st, e := h.ensureFiles()
	if e != nil {
		return nil, e
	}
	switch ref.StoreHint {
	case "github":
		// Look for a local GitHub profile matching the URL (needed only for private repos).
		if list, err := st.List(); err == nil {
			for _, p := range list {
				if p.Kind != "github" {
					continue
				}
				if p.Repo != "" && len(ref.BlobURLs) > 0 && strings.Contains(ref.BlobURLs[0], "/"+p.Repo+"/") {
					if p.Token == "" {
						p.Token, _ = files.DetectGHCLIToken(ctx)
					}
					return h.openBlobStore(p)
				}
			}
		}
		// Public encrypted-only drop repo (or tokenless download): zero credentials needed!
		return h.openBlobStore(files.StorageProfile{Name: "github_public", Kind: "github"})

	case "s3":
		// Presigned S3/R2 GET URLs require zero credentials on the receiver!
		return h.openBlobStore(files.StorageProfile{Name: "s3_presigned", Kind: "s3"})

	default:
		return nil, errs.New("validation_error", "unsupported blob store hint "+ref.StoreHint, "update Ostio on both computers")
	}
}

// AnswerTalk applies the receiver human's decision, downloading & verifying remote attachments before releasing on allow/each.
func (h *Hub) AnswerTalk(ctx context.Context, talkID, how string, seen []string) *errs.Error {
	if how != "allow" && how != "each" {
		return h.talks.Answer(talkID, how, seen)
	}
	heldMsgs, e := h.talks.heldMessagesForAnswer(talkID, seen)
	if e != nil {
		return e
	}
	if len(heldMsgs) == 0 {
		return h.talks.Answer(talkID, how, seen)
	}

	q, _, _, e := h.ensureFiles()
	if e != nil {
		return e
	}
	localPaths := map[string][]string{}
	for _, msg := range heldMsgs {
		person, _, far := strings.Cut(msg.From, "/")
		paths := make([]string, len(msg.Attachments))
		for idx, ref := range msg.Attachments {
			if ref.LocalPath != "" {
				paths[idx] = ref.LocalPath
				continue
			}
			switch ref.Transport {
			case "relay":
				if !far {
					return errs.New("validation_error", "relay attachment missing remote sender", "")
				}
				r, e := h.findReachForPerson(person)
				if e != nil {
					return e
				}
				p, e := q.ReceiveRelay(ctx, ref, &relayChunkFetcher{hub: h, reach: r})
				if e != nil {
					return e
				}
				paths[idx] = p

			case "blob":
				store, e := h.resolveBlobStoreForDownload(ctx, ref)
				if e != nil {
					return e
				}
				p, e := q.ReceiveBlob(ctx, ref, store)
				if e != nil {
					return e
				}
				paths[idx] = p

			case "local":
				if ref.LocalPath == "" {
					return errs.New("not_found", "local file is missing from quarantine", "ask the sender to resend")
				}
				paths[idx] = ref.LocalPath

			default:
				return errs.New("validation_error", "unsupported file transport "+ref.Transport, "")
			}
		}
		localPaths[msg.ID] = paths
	}
	return h.talks.answerWithLocalPaths(talkID, how, seen, localPaths)
}

func (h *Hub) pendingSendsSnapshot() []PendingSend {
	h.filesMu.Lock()
	defer h.filesMu.Unlock()
	if len(h.pendingSends) == 0 {
		return nil
	}
	out := make([]PendingSend, 0, len(h.pendingSends))
	for _, e := range h.pendingSends {
		cp := e.view
		cp.Files = slices.Clone(e.view.Files)
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b PendingSend) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

func (h *Hub) storageProfilesRedacted() []files.StorageProfile {
	_, _, st, e := h.ensureFiles()
	if e != nil {
		return nil
	}
	list, e := st.List()
	if e != nil || len(list) == 0 {
		return nil
	}
	out := make([]files.StorageProfile, 0, len(list))
	for _, p := range list {
		out = append(out, p.Redacted())
	}
	return out
}

// StorageOverview returns redacted storage profiles and GitHub auto-detection hints.
func (h *Hub) StorageOverview(folder string) (StorageOverview, *errs.Error) {
	_, _, st, e := h.ensureFiles()
	if e != nil {
		return StorageOverview{}, e
	}
	list, e := st.List()
	if e != nil {
		return StorageOverview{}, e
	}
	redacted := make([]files.StorageProfile, 0, len(list))
	for _, p := range list {
		redacted = append(redacted, p.Redacted())
	}
	suggested := ""
	if strings.TrimSpace(folder) != "" {
		suggested, _ = files.DetectGitHubRemote(folder)
	}
	_, hasGHCLI := files.DetectGHCLIToken(context.Background())
	return StorageOverview{
		Profiles:      redacted,
		HasGHCLI:      hasGHCLI,
		SuggestedRepo: suggested,
	}, nil
}

// StorageAdd adds (and optionally creates/verifies) a Shared Space profile, returning the redacted copy.
func (h *Hub) StorageAdd(ctx context.Context, req StorageAddRequest) (files.StorageProfile, *errs.Error) {
	_, _, st, e := h.ensureFiles()
	if e != nil {
		return files.StorageProfile{}, e
	}
	p := req.Profile
	if p.Kind == "github" && p.Token == "" {
		p.Token, _ = files.DetectGHCLIToken(ctx)
	}
	if p.Kind == "github" && req.CreateRepo {
		if p.Token == "" {
			return files.StorageProfile{}, errs.New("auth_required", "GitHub token required to create a repository", "sign in with `gh auth login` or pass --token")
		}
		repoName := strings.TrimSpace(p.Repo)
		if repoName == "" {
			repoName = "ostio-drops"
		}
		if _, n, ok := strings.Cut(repoName, "/"); ok {
			repoName = n
		}
		tmp, e := h.openBlobStore(files.StorageProfile{Name: "github_setup", Kind: "github", Private: p.Private, Token: p.Token})
		if e != nil {
			return files.StorageProfile{}, e
		}
		gh, ok := tmp.(*files.GitHubStore)
		if !ok {
			return files.StorageProfile{}, errs.New("internal_error", "GitHub store does not support repo creation", "")
		}
		fullRepo, e := gh.CreateRepo(ctx, repoName, p.Private)
		if e != nil {
			return files.StorageProfile{}, e
		}
		if p.Private && strings.TrimSpace(req.Collaborator) != "" {
			if e := gh.AddCollaborator(ctx, req.Collaborator); e != nil {
				return files.StorageProfile{}, e
			}
		}
		p.Repo = fullRepo
		if p.Name == "" {
			p.Name = sanitizeProfileName("github_" + repoName)
		}
	}
	if p.Kind == "github" && req.Verify && !req.CreateRepo {
		store, e := h.openBlobStore(p)
		if e != nil {
			return files.StorageProfile{}, e
		}
		if gh, ok := store.(*files.GitHubStore); ok {
			if e := gh.VerifyAccess(ctx); e != nil {
				return files.StorageProfile{}, e
			}
		}
	}
	if e := st.Put(p); e != nil {
		return files.StorageProfile{}, e
	}
	return p.Redacted(), nil
}

// StorageRemove removes a storage profile by name.
func (h *Hub) StorageRemove(name string) *errs.Error {
	_, _, st, e := h.ensureFiles()
	if e != nil {
		return e
	}
	return st.Delete(name)
}

// Ensure fs.ErrNotExist import stays clean if needed.
var _ = errors.Is
var _ = fs.ErrNotExist
