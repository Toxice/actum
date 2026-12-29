package files

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

const defaultPresignTTL = 24 * time.Hour

// S3Config configures a pure-stdlib AWS SigV4 S3Store (Cloudflare R2, AWS S3, MinIO).
type S3Config struct {
	Name       string
	Endpoint   string // e.g. https://<acct>.r2.cloudflarestorage.com
	Bucket     string
	Region     string // default "auto"
	Prefix     string // default "drops/"
	AccessKey  string
	SecretKey  string
	PresignTTL time.Duration // default 24h
	HTTPClient *http.Client
	Now        func() time.Time
}

// S3Store implements BlobStore with pure Go stdlib AWS Signature Version 4.
// PutChunk mints 24-hour presigned GET URLs so teammates can fetch ciphertext with zero bucket credentials.
type S3Store struct {
	cfg      S3Config
	endpoint *url.URL
	http     *http.Client
	now      func() time.Time
}

// NewS3Store validates cfg and constructs an S3Store.
func NewS3Store(cfg S3Config) (*S3Store, *errs.Error) {
	if cfg.Name == "" {
		cfg.Name = "s3"
	}
	if cfg.Region == "" {
		cfg.Region = "auto"
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "drops/"
	}
	if !strings.HasSuffix(cfg.Prefix, "/") {
		cfg.Prefix += "/"
	}
	if cfg.PresignTTL <= 0 {
		cfg.PresignTTL = defaultPresignTTL
	}
	var parsed *url.URL
	if strings.TrimSpace(cfg.Endpoint) != "" {
		u, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/"))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, errs.New("validation_error", "invalid S3 endpoint "+cfg.Endpoint, `pass an origin like "https://<acct>.r2.cloudflarestorage.com"`)
		}
		parsed = u
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &S3Store{cfg: cfg, endpoint: parsed, http: hc, now: nowFn}, nil
}

func (s *S3Store) Name() string { return s.cfg.Name }
func (s *S3Store) Kind() string { return "s3" }

func (s *S3Store) objectKey(transferID string, index int) string {
	return fmt.Sprintf("%s%s/part-%03d.enc", s.cfg.Prefix, transferID, index)
}

func (s *S3Store) objectURL(key string) string {
	return s.endpoint.String() + "/" + url.PathEscape(s.cfg.Bucket) + "/" + escapeS3Path(key)
}

// PutChunk uploads ciphertext using SigV4 PUT and returns a presigned GET URL valid for PresignTTL.
func (s *S3Store) PutChunk(ctx context.Context, transferID string, index int, ciphertext []byte) (string, *errs.Error) {
	if s.endpoint == nil || s.cfg.Bucket == "" || s.cfg.AccessKey == "" || s.cfg.SecretKey == "" {
		return "", errs.New("validation_error", "S3 endpoint, bucket, and credentials are required for upload",
			"configure them with ostio storage add --type s3")
	}
	key := s.objectKey(transferID, index)
	target := s.objectURL(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(ciphertext))
	if err != nil {
		return "", errs.New("internal_error", err.Error(), "")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = int64(len(ciphertext))
	s.signRequest(req, sha256Hex(ciphertext))

	resp, err := s.http.Do(req)
	if err != nil {
		return "", errs.New("network_error", "S3 upload failed: "+err.Error(), "check endpoint and network")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		return "", &errs.Error{
			Code:    "s3_error",
			Message: fmt.Sprintf("S3 PUT returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))),
			Fix:     "check bucket permissions and S3 credentials",
			Status:  resp.StatusCode,
		}
	}
	return s.presignGET(key), nil
}

// GetChunk fetches ciphertext from a presigned GET URL (works with zero credentials on the receiver!).
func (s *S3Store) GetChunk(ctx context.Context, refURL string) ([]byte, *errs.Error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, refURL, nil)
	if err != nil {
		return nil, errs.New("validation_error", "invalid S3 chunk URL: "+err.Error(), "")
	}
	// If URL is not already presigned and we have credentials, sign the GET request.
	if !strings.Contains(refURL, "X-Amz-Signature=") && s.cfg.AccessKey != "" && s.cfg.SecretKey != "" {
		s.signRequest(req, sha256Hex(nil))
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, errs.New("network_error", "S3 download failed: "+err.Error(), "check network and try again")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &errs.Error{
			Code:    "s3_error",
			Message: fmt.Sprintf("S3 GET returned HTTP %d", resp.StatusCode),
			Fix:     "the presigned link may have expired; ask the sender to re-send",
			Status:  resp.StatusCode,
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, BlobChunkSize+(1<<20)+1))
	if err != nil {
		return nil, errs.New("network_error", err.Error(), "try again")
	}
	if int64(len(data)) > BlobChunkSize+(1<<20) {
		return nil, errs.New("too_large", "downloaded chunk exceeded maximum chunk size", "refuse corrupted object")
	}
	return data, nil
}

// DeleteTransfer lists and deletes all objects under <prefix><transferID>/.
func (s *S3Store) DeleteTransfer(ctx context.Context, transferID string) *errs.Error {
	if s.endpoint == nil || s.cfg.Bucket == "" || s.cfg.AccessKey == "" || s.cfg.SecretKey == "" {
		return nil
	}
	prefix := s.cfg.Prefix + transferID + "/"
	listURL := s.endpoint.String() + "/" + url.PathEscape(s.cfg.Bucket) + "?list-type=2&prefix=" + url.QueryEscape(prefix)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return errs.New("internal_error", err.Error(), "")
	}
	s.signRequest(req, sha256Hex(nil))
	resp, err := s.http.Do(req)
	if err != nil {
		return errs.New("network_error", err.Error(), "")
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var list struct {
		Contents []struct {
			Key string `xml:"Key"`
		} `xml:"Contents"`
	}
	if xml.Unmarshal(raw, &list) != nil {
		return nil
	}
	for _, obj := range list.Contents {
		dReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.objectURL(obj.Key), nil)
		if err != nil {
			continue
		}
		s.signRequest(dReq, sha256Hex(nil))
		if dResp, err := s.http.Do(dReq); err == nil {
			io.Copy(io.Discard, dResp.Body)
			dResp.Body.Close()
		}
	}
	return nil
}

// --- Pure Go stdlib AWS Signature Version 4 ---

func (s *S3Store) signRequest(req *http.Request, payloadHash string) {
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := canonicalQueryString(req.URL.Query())
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", req.URL.Host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.cfg.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	sig := hex.EncodeToString(hmacSHA256(signingKey(s.cfg.SecretKey, dateStamp, s.cfg.Region, "s3"), stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKey, scope, signedHeaders, sig))
}

func (s *S3Store) presignGET(key string) string {
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.cfg.Region)
	expires := int(s.cfg.PresignTTL.Seconds())
	if expires < 60 {
		expires = 60
	}
	if expires > 7*24*3600 {
		expires = 7 * 24 * 3600
	}

	u, _ := url.Parse(s.objectURL(key))
	q := url.Values{}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", s.cfg.AccessKey+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.Itoa(expires))
	q.Set("X-Amz-SignedHeaders", "host")

	canonicalURI := u.EscapedPath()
	canonicalQuery := canonicalQueryString(q)
	canonicalHeaders := "host:" + u.Host + "\n"
	canonicalReq := strings.Join([]string{
		http.MethodGet,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")

	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	sig := hex.EncodeToString(hmacSHA256(signingKey(s.cfg.SecretKey, dateStamp, s.cfg.Region, "s3"), stringToSign))
	return u.String() + "?" + canonicalQuery + "&X-Amz-Signature=" + sig
}

func signingKey(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	return hmacSHA256(kService, "aws4_request")
}

func hmacSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))
	return mac.Sum(nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func escapeS3Path(key string) string {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i, p := range parts {
		parts[i] = awsURLEncode(p)
	}
	return strings.Join(parts, "/")
}

func canonicalQueryString(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var parts []string
	for _, k := range keys {
		vals := slices.Clone(q[k])
		slices.Sort(vals)
		for _, v := range vals {
			parts = append(parts, awsURLEncode(k)+"="+awsURLEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

// awsURLEncode follows RFC 3986 unreserved characters (encoding space as %20, not +).
func awsURLEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
