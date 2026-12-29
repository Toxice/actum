package files_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/files"
)

func TestStorageStoreCRUDRedactionAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hub")
	s := files.NewStorageStore(dir)

	if list, e := s.List(); e != nil || len(list) != 0 {
		t.Fatalf("empty List = %v, %v", list, e)
	}
	gh := files.StorageProfile{Name: "team_gh", Kind: "github", Repo: "Toxice/drops", Private: true, Token: "ghp_secret_123", Default: true}
	if e := s.Put(gh); e != nil {
		t.Fatalf("Put gh: %v", e)
	}
	s3 := files.StorageProfile{Name: "team_r2", Kind: "s3", Endpoint: "https://r2.example.com", Bucket: "drops", AccessKey: "ak", SecretKey: "sk", Default: true}
	if e := s.Put(s3); e != nil {
		t.Fatalf("Put s3: %v", e)
	}

	// Default moved to team_r2 and cleared on team_gh.
	def, ok, e := s.Default()
	if e != nil || !ok || def.Name != "team_r2" {
		t.Fatalf("Default = %+v, %v, %v", def, ok, e)
	}
	gotGH, ok, _ := s.Get("team_gh")
	if !ok || gotGH.Default || gotGH.Token != "ghp_secret_123" {
		t.Fatalf("team_gh = %+v", gotGH)
	}

	// Redacted strips all tokens/keys.
	redGH := gotGH.Redacted()
	if redGH.Token != "" {
		t.Errorf("Redacted leaked GitHub token")
	}
	redS3 := def.Redacted()
	if redS3.AccessKey != "" || redS3.SecretKey != "" {
		t.Errorf("Redacted leaked S3 keys")
	}

	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(filepath.Join(dir, "storage.json")); st.Mode().Perm() != 0o600 {
			t.Errorf("storage.json mode = %v", st.Mode().Perm())
		}
	}

	if e := s.Delete("team_r2"); e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := s.Get("team_r2"); ok {
		t.Error("team_r2 still present after Delete")
	}

	// Corrupt storage.json must refuse reads/writes without overwriting.
	_ = os.WriteFile(filepath.Join(dir, "storage.json"), []byte("{bad"), 0o600)
	if _, e := s.List(); e == nil {
		t.Error("List succeeded on corrupt storage.json")
	}
	if e := s.Put(gh); e == nil {
		t.Error("Put overwrote corrupt storage.json")
	}
}

func TestGitHubStoreCreateRepoUploadDownloadAndDelete(t *testing.T) {
	var mu sync.Mutex
	var createdRepo string
	var createdPrivate bool
	var collabAdded string
	var releaseCreated bool
	type mockAsset struct {
		id   int64
		name string
		data []byte
	}
	assets := map[int64]*mockAsset{}
	var nextID int64 = 100

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		// Create repo: POST /user/repos
		if r.Method == http.MethodPost && r.URL.Path == "/user/repos" {
			if r.Header.Get("Authorization") != "Bearer test_pat" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var req struct {
				Name    string `json:"name"`
				Private bool   `json:"private"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			createdRepo = "alice/" + req.Name
			createdPrivate = req.Private
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"full_name": createdRepo})
			return
		}
		// Add collaborator: PUT /repos/alice/ostio-drops/collaborators/bob
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/collaborators/") {
			collabAdded = filepath.Base(r.URL.Path)
			w.WriteHeader(http.StatusCreated)
			return
		}
		// Verify repo: GET /repos/alice/ostio-drops
		if r.Method == http.MethodGet && r.URL.Path == "/repos/alice/ostio-drops" {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]string{"full_name": "alice/ostio-drops"})
			return
		}
		// Get release by tag
		if r.Method == http.MethodGet && r.URL.Path == "/repos/alice/ostio-drops/releases/tags/ostio-drops" {
			if !releaseCreated {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 42})
			return
		}
		// Create release
		if r.Method == http.MethodPost && r.URL.Path == "/repos/alice/ostio-drops/releases" {
			releaseCreated = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 42})
			return
		}
		// Upload asset
		if r.Method == http.MethodPost && r.URL.Path == "/repos/alice/ostio-drops/releases/42/assets" {
			name := r.URL.Query().Get("name")
			data, _ := io.ReadAll(r.Body)
			nextID++
			id := nextID
			assets[id] = &mockAsset{id: id, name: name, data: data}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                   id,
				"url":                  fmt.Sprintf("%s/repos/alice/ostio-drops/releases/assets/%d", srv.URL, id),
				"browser_download_url": fmt.Sprintf("%s/public-dl/%d", srv.URL, id),
			})
			return
		}
		// List assets
		if r.Method == http.MethodGet && r.URL.Path == "/repos/alice/ostio-drops/releases/42/assets" {
			var list []map[string]any
			for _, a := range assets {
				list = append(list, map[string]any{"id": a.id, "name": a.name})
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		// Download private API asset (requires Bearer token)
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/alice/ostio-drops/releases/assets/") {
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			idStr := strings.TrimPrefix(r.URL.Path, "/repos/alice/ostio-drops/releases/assets/")
			id, _ := strconv.ParseInt(idStr, 10, 64)
			if a, ok := assets[id]; ok {
				_, _ = w.Write(a.data)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Public download (zero auth required)
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/public-dl/") {
			idStr := strings.TrimPrefix(r.URL.Path, "/public-dl/")
			id, _ := strconv.ParseInt(idStr, 10, 64)
			if a, ok := assets[id]; ok {
				_, _ = w.Write(a.data)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Delete asset
		if r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/repos/alice/ostio-drops/releases/assets/") {
			idStr := strings.TrimPrefix(r.URL.Path, "/repos/alice/ostio-drops/releases/assets/")
			id, _ := strconv.ParseInt(idStr, 10, 64)
			delete(assets, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	// 1. Create private repo + invite collaborator + verify access.
	gh, e := files.NewGitHubStore(files.GitHubConfig{
		Name: "alice_gh", Token: "test_pat", APIBase: srv.URL, UploadBase: srv.URL,
	})
	if e != nil {
		t.Fatal(e)
	}
	full, e := gh.CreateRepo(context.Background(), "ostio-drops", true)
	if e != nil || full != "alice/ostio-drops" || !createdPrivate {
		t.Fatalf("CreateRepo = %q (private=%v), %v", full, createdPrivate, e)
	}
	if e := gh.AddCollaborator(context.Background(), "bob"); e != nil || collabAdded != "bob" {
		t.Fatalf("AddCollaborator = %v (got %q)", e, collabAdded)
	}
	if e := gh.VerifyAccess(context.Background()); e != nil {
		t.Fatalf("VerifyAccess: %v", e)
	}

	// 2. Full encrypted upload + download via Quarantine (verifying ZERO plaintext sent to GitHub!).
	work := t.TempDir()
	payload := bytes.Repeat([]byte("super-sensitive-project-artifact-line\n"), 80)
	src := writeFile(t, work, "artifact.log", payload)
	ins, e := files.NewPolicyInspector(filepath.Join(t.TempDir(), "hub")).Inspect(src, work)
	if e != nil {
		t.Fatal(e)
	}
	senderQ, _ := files.NewQuarantine(files.QuarantineConfig{Dir: filepath.Join(t.TempDir(), "sq")})
	recvQ, _ := files.NewQuarantine(files.QuarantineConfig{Dir: filepath.Join(t.TempDir(), "rq")})

	ref, e := senderQ.StageAndUploadBlob(context.Background(), ins, gh, 1024)
	if e != nil || len(ref.BlobURLs) != 3 {
		t.Fatalf("StageAndUploadBlob = %+v, %v", ref, e)
	}
	mu.Lock()
	for _, a := range assets {
		if bytes.Contains(a.data, []byte("super-sensitive-project-artifact")) {
			t.Fatalf("GitHub asset %s received plaintext!", a.name)
		}
	}
	mu.Unlock()

	gotPath, e := recvQ.ReceiveBlob(context.Background(), ref, gh)
	if e != nil {
		t.Fatalf("ReceiveBlob: %v", e)
	}
	gotBytes, _ := os.ReadFile(gotPath)
	if !bytes.Equal(gotBytes, payload) {
		t.Fatal("decrypted GitHub blob mismatch")
	}

	// 3. DeleteTransfer removes all assets for ref.ID.
	if e := gh.DeleteTransfer(context.Background(), ref.ID); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	if len(assets) != 0 {
		t.Errorf("expected 0 remaining assets after DeleteTransfer, got %d", len(assets))
	}
	mu.Unlock()

	// 4. Public encrypted-only repo allows a credential-less receiver to download ciphertext and decrypt!
	pubSender, _ := files.NewGitHubStore(files.GitHubConfig{
		Name: "pub_gh", Repo: "alice/ostio-drops", Private: false, Token: "test_pat", APIBase: srv.URL, UploadBase: srv.URL,
	})
	pubRecv, _ := files.NewGitHubStore(files.GitHubConfig{
		Name: "pub_recv", Repo: "alice/ostio-drops", Private: false, Token: "", APIBase: srv.URL, UploadBase: srv.URL,
	})
	pubRef, e := senderQ.StageAndUploadBlob(context.Background(), ins, pubSender, 1024)
	if e != nil {
		t.Fatal(e)
	}
	pubPath, e := recvQ.ReceiveBlob(context.Background(), pubRef, pubRecv)
	if e != nil {
		t.Fatalf("public encrypted-only ReceiveBlob with zero token failed: %v", e)
	}
	if b, _ := os.ReadFile(pubPath); !bytes.Equal(b, payload) {
		t.Fatal("public encrypted-only decrypted payload mismatch")
	}
}

func TestDetectGitHubRemote(t *testing.T) {
	for name, remoteURL := range map[string]string{
		"https": "https://github.com/Toxice/ostio-cli.git",
		"ssh":   "git@github.com:Toxice/ostio-cli.git",
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			sub := filepath.Join(root, "internal", "sub")
			_ = os.MkdirAll(sub, 0o755)
			writeFile(t, root, ".git/config", []byte("[remote \"origin\"]\n\turl = "+remoteURL+"\n"))
			got, ok := files.DetectGitHubRemote(sub)
			if !ok || got != "Toxice/ostio-cli" {
				t.Errorf("DetectGitHubRemote = %q, %v", got, ok)
			}
		})
	}
}

func TestS3StoreSigV4PresignedAndZeroCredReceiver(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	var sawAuthHeader bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			if strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
				sawAuthHeader = true
			}
			data, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = data
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			if r.URL.Query().Get("list-type") == "2" {
				prefix := "/" + "mybucket" + "/" + r.URL.Query().Get("prefix")
				var b strings.Builder
				b.WriteString(`<ListBucketResult>`)
				for p := range objects {
					if strings.HasPrefix(p, prefix) {
						key := strings.TrimPrefix(p, "/mybucket/")
						b.WriteString("<Contents><Key>" + key + "</Key></Contents>")
					}
				}
				b.WriteString(`</ListBucketResult>`)
				_, _ = w.Write([]byte(b.String()))
				return
			}
			// Verify presigned query parameters exist for credential-less download.
			if r.URL.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || r.URL.Query().Get("X-Amz-Signature") == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if data, ok := objects[r.URL.Path]; ok {
				_, _ = w.Write(data)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC)
	senderS3, e := files.NewS3Store(files.S3Config{
		Name: "r2", Endpoint: srv.URL, Bucket: "mybucket", Region: "auto",
		AccessKey: "AKIA_TEST", SecretKey: "SECRET_TEST", Now: func() time.Time { return now },
	})
	if e != nil {
		t.Fatal(e)
	}
	// Receiver has ZERO S3 credentials — downloads purely via presigned GET URLs!
	recvS3, e := files.NewS3Store(files.S3Config{Name: "anon"})
	if e != nil {
		t.Fatal(e)
	}

	work := t.TempDir()
	payload := bytes.Repeat([]byte("r2-encrypted-chunk-test-data\n"), 90)
	src := writeFile(t, work, "dump.log", payload)
	ins, _ := files.NewPolicyInspector(filepath.Join(t.TempDir(), "hub")).Inspect(src, work)
	senderQ, _ := files.NewQuarantine(files.QuarantineConfig{Dir: filepath.Join(t.TempDir(), "sq")})
	recvQ, _ := files.NewQuarantine(files.QuarantineConfig{Dir: filepath.Join(t.TempDir(), "rq")})

	ref, e := senderQ.StageAndUploadBlob(context.Background(), ins, senderS3, 1024)
	if e != nil || len(ref.BlobURLs) != 3 {
		t.Fatalf("StageAndUploadBlob S3 = %+v, %v", ref, e)
	}
	if !sawAuthHeader {
		t.Error("S3 PUT missing AWS4-HMAC-SHA256 Authorization header")
	}
	for _, u := range ref.BlobURLs {
		if !strings.Contains(u, "X-Amz-Signature=") || !strings.Contains(u, "X-Amz-Expires=86400") {
			t.Errorf("expected presigned URL, got %s", u)
		}
	}
	mu.Lock()
	for k, v := range objects {
		if bytes.Contains(v, []byte("r2-encrypted-chunk-test-data")) {
			t.Fatalf("S3 object %s received plaintext!", k)
		}
	}
	mu.Unlock()

	gotPath, e := recvQ.ReceiveBlob(context.Background(), ref, recvS3)
	if e != nil {
		t.Fatalf("credential-less S3 ReceiveBlob failed: %v", e)
	}
	if b, _ := os.ReadFile(gotPath); !bytes.Equal(b, payload) {
		t.Fatal("decrypted S3 blob mismatch")
	}

	if e := senderS3.DeleteTransfer(context.Background(), ref.ID); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	if len(objects) != 0 {
		t.Errorf("expected 0 objects after DeleteTransfer, got %d", len(objects))
	}
	mu.Unlock()
}
