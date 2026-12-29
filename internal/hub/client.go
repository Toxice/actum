package hub

// The control routes for Go: the commands now, a terminal screen later.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/toxice/actum/internal/disk"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/files"
)

const clientWait = 45 * time.Second // connect and confirm ask another hub, which may take 15 seconds each

// controlFile is control.json, there while a hub runs.
type controlFile struct {
	Port int    `json:"port"`
	Key  string `json:"key"`
}

// Client talks to the running hub with its control key.
type Client struct {
	base, key string
	http      *http.Client
}

func notRunning() *errs.Error {
	return errs.New("hub_not_running", "no hub is running", "start it: actum hub")
}

// Dial finds the hub of the folder dir. control.json is believed only while a hub holds the lock: after a
// crash another program may have its port, and must not be sent the key.
func Dial(dir string) (*Client, *errs.Error) {
	lock, err := os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_RDWR, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notRunning()
	}
	if err != nil {
		return nil, asError(err)
	}
	defer lock.Close()
	// a hub that starts in the instant we hold the lock finds it taken, and tries again (takeLock)
	free, err := disk.TryLock(lock)
	if err != nil {
		return nil, asError(err)
	}
	if free {
		disk.Unlock(lock)
		return nil, notRunning()
	}
	var f controlFile
	data, err := os.ReadFile(filepath.Join(dir, "control.json"))
	if err != nil || json.Unmarshal(data, &f) != nil || f.Key == "" {
		return nil, notRunning()
	}
	return &Client{"http://127.0.0.1:" + strconv.Itoa(f.Port), f.Key, noRedirect(clientWait)}, nil
}

// call sends in, when it is not nil, and reads the answer into out, when it is not nil.
func (c *Client) call(method, path string, in, out any) *errs.Error {
	return c.callContext(context.Background(), method, path, in, out)
}

func (c *Client) callContext(ctx context.Context, method, path string, in, out any) *errs.Error {
	var send io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return asError(err)
		}
		send = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, send)
	if err != nil {
		return asError(err)
	}
	req.Header.Set("X-Actum-Hub", c.key)
	req.Header.Set("Origin", c.base) // only /api/login/trade needs it
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return errs.New("hub_not_running", "the hub does not answer: "+err.Error(), "start it again: actum hub")
	}
	defer resp.Body.Close()
	// the most one session can have to get is about 20 MB as JSON
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err == nil && resp.StatusCode == http.StatusOK {
		if out == nil {
			return nil
		}
		err = json.Unmarshal(data, out)
		if err == nil {
			return nil
		}
	}
	var got struct{ Error *errs.Error }
	if json.Unmarshal(data, &got) == nil && got.Error != nil {
		return got.Error
	}
	return errs.New("internal_error", "the hub's answer cannot be read (status "+strconv.Itoa(resp.StatusCode)+")", "check that the hub and this command are the same version")
}

// Login is a new link to the page.
func (c *Client) Login() (string, *errs.Error) {
	var got struct{ Link string }
	e := c.call("POST", "/api/login", nil, &got)
	return got.Link, e
}

// Trade gives a login for a link's code.
func (c *Client) Trade(code, device string) (string, *errs.Error) {
	var got struct{ Login string }
	e := c.call("POST", "/api/login/trade", tradeForm{code, device}, &got)
	return got.Login, e
}

func (c *Client) Logins() ([]Login, *errs.Error) {
	var got struct{ Logins []Login }
	e := c.call("GET", "/api/logins", nil, &got)
	return got.Logins, e
}

func (c *Client) EndLogin(id string) *errs.Error {
	return c.call("DELETE", "/api/logins/"+url.PathEscape(id), nil, nil)
}

func (c *Client) State() (State, *errs.Error) {
	var s State
	e := c.call("GET", "/api/state", nil, &s)
	return s, e
}

// Agent does op, which is start, stop or reload.
func (c *Client) Agent(name, op string) *errs.Error {
	return c.call("POST", "/api/agents/"+url.PathEscape(name)+"/"+url.PathEscape(op), nil, nil)
}

func (c *Client) Invite(name string, other bool, actions []string) (Invitation, *errs.Error) {
	var got Invitation
	e := c.call("POST", "/api/invites", inviteForm{name, other, actions}, &got)
	return got, e
}

// Open makes the hub reachable from outside, at url or with url "" through cloudflared.
func (c *Client) Open(url string) (address string, e *errs.Error) {
	var got struct{ Address string }
	e = c.call("POST", "/api/open", openForm{url}, &got)
	return got.Address, e
}

// Shut closes the hub to other computers again.
func (c *Client) Shut() *errs.Error { return c.call("DELETE", "/api/open", nil, nil) }

// Connect asks the hub behind link to let us in, as name here; with back they may ask to reach us.
func (c *Client) Connect(link, name string, back bool) *errs.Error {
	return c.call("POST", "/api/connect", connectForm{link, name, back}, nil)
}

func (c *Client) Confirm(id string, allowed, sessions []string, perHour int, back bool) *errs.Error {
	return c.call("POST", "/api/requests/"+url.PathEscape(id)+"/confirm", confirmForm{allowed, sessions, perHour, back}, nil)
}

func (c *Client) Refuse(id string) *errs.Error {
	return c.call("POST", "/api/requests/"+url.PathEscape(id)+"/refuse", nil, nil)
}

func (c *Client) Update(name string, change Change) *errs.Error {
	return c.call("PATCH", "/api/connections/"+url.PathEscape(name), change, nil)
}

func (c *Client) Remove(name string) *errs.Error {
	return c.call("DELETE", "/api/connections/"+url.PathEscape(name), nil, nil)
}

// Tick makes exactly the sessions in ids the ones that person may reach.
func (c *Client) Tick(person string, ids []string) *errs.Error {
	return c.call("PUT", "/api/people/"+url.PathEscape(person)+"/sessions", tickForm{ids}, nil)
}

// Forget drops an agent we can reach.
func (c *Client) Forget(name string) *errs.Error {
	return c.call("DELETE", "/api/reach/"+url.PathEscape(name), nil, nil)
}

// Offers is what the agent we can reach lets us call.
func (c *Client) Offers(name string) ([]RemoteOffer, *errs.Error) {
	var got struct{ Actions []RemoteOffer }
	e := c.call("GET", "/api/reach/"+url.PathEscape(name)+"/offers", nil, &got)
	return got.Actions, e
}

// ForgetPending stops asking to connect.
func (c *Client) ForgetPending(name string) *errs.Error {
	return c.call("DELETE", "/api/pending/"+url.PathEscape(name), nil, nil)
}

// Share shares a session, or changes it. Its Push goes to the hub and never comes back.
func (c *Client) Share(s Session) *errs.Error {
	return c.call("POST", "/api/sessions", storedSession{s, s.Push}, nil)
}

func sessionPath(id string) string { return "/api/sessions/" + url.PathEscape(id) }

func (c *Client) Unshare(id string) *errs.Error {
	return c.call("DELETE", sessionPath(id), nil, nil)
}

// Mark records what a session's hooks say.
func (c *Client) Mark(id, status string, asks bool) *errs.Error {
	return c.call("POST", sessionPath(id)+"/mark", markForm{status, asks}, nil)
}

func (c *Client) SendMessage(fromID, to, text string) (Receipt, *errs.Error) {
	return c.SendMessageWithFiles(fromID, to, text, nil, "")
}

// SendMessageWithFiles sends a message with optional local file paths and preferred Shared Space profile hint.
func (c *Client) SendMessageWithFiles(fromID, to, text string, filePaths []string, via string) (Receipt, *errs.Error) {
	var got Receipt
	e := c.call("POST", sessionPath(fromID)+"/send", sendForm{To: to, Text: text, Files: filePaths, Via: via}, &got)
	return got, e
}

// ChoosePendingSend submits the sender human's transport choice for a pending file send.
func (c *Client) ChoosePendingSend(ctx context.Context, id string, choice SendChoice) (Receipt, *errs.Error) {
	var got Receipt
	e := c.callContext(ctx, "POST", "/api/files/pending/"+url.PathEscape(id)+"/choose", choice, &got)
	return got, e
}

// StorageList returns redacted storage profiles and GitHub auto-detection hints.
func (c *Client) StorageList(folder string) (StorageOverview, *errs.Error) {
	var got StorageOverview
	q := ""
	if folder != "" {
		q = "?folder=" + url.QueryEscape(folder)
	}
	e := c.call("GET", "/api/storage"+q, nil, &got)
	return got, e
}

// StorageAdd adds or creates a Shared Space profile in ~/.actum/hub/storage.json.
func (c *Client) StorageAdd(ctx context.Context, req StorageAddRequest) (files.StorageProfile, *errs.Error) {
	var got files.StorageProfile
	e := c.callContext(ctx, "POST", "/api/storage", req, &got)
	return got, e
}

// StorageRemove deletes a Shared Space profile by name.
func (c *Client) StorageRemove(name string) *errs.Error {
	return c.call("DELETE", "/api/storage/"+url.PathEscape(name), nil, nil)
}

// WaitMessage blocks until the session has n messages to get, or should not wait on (again), as Talks.Wait does.
// When ctx ends, it returns zeros and no error.
func (c *Client) WaitMessage(ctx context.Context, id string) (n int, again bool, e *errs.Error) {
	for ctx.Err() == nil {
		var got waitAnswer
		e = c.callContext(ctx, "GET", sessionPath(id)+"/wait", nil, &got)
		if ctx.Err() != nil {
			break
		}
		if e != nil || got.N > 0 || got.Again {
			return got.N, got.Again, e
		}
	}
	return 0, false, nil
}

// Take is the messages that wait for the session. They stay until Ack.
func (c *Client) Take(id string) ([]Message, *errs.Error) {
	var got struct{ Messages []Message }
	e := c.call("GET", sessionPath(id)+"/messages", nil, &got)
	return got.Messages, e
}

func (c *Client) Ack(id string, messages []string) *errs.Error {
	return c.call("POST", sessionPath(id)+"/ack", ackForm{messages}, nil)
}

// Claim reserves waiting messages for one taker at a time under a short in-memory lease.
func (c *Client) Claim(ctx context.Context, id string, maxBytes int, midTask bool) (ClaimResult, *errs.Error) {
	var got ClaimResult
	e := c.callContext(ctx, "POST", sessionPath(id)+"/claim", claimForm{MaxBytes: maxBytes, MidTask: midTask}, &got)
	return got, e
}

// Answer is the user's word on a conversation, as Talks.Answer takes it.
func (c *Client) Answer(talk, how string, seen []string) *errs.Error {
	return c.call("POST", "/api/talks/"+url.PathEscape(talk)+"/"+url.PathEscape(how), answerForm{seen}, nil)
}

// SetAfterTurnOnly switches a conversation between mid-task delivery (false) and after-turn-only (true).
func (c *Client) SetAfterTurnOnly(talk string, only bool) *errs.Error {
	return c.call("POST", "/api/talks/"+url.PathEscape(talk)+"/delivery", deliveryForm{AfterTurnOnly: only}, nil)
}

// Write is the user's own message to both sessions of a conversation.
func (c *Client) Write(talk, text string) *errs.Error {
	return c.call("POST", "/api/talks/"+url.PathEscape(talk)+"/write", writeForm{text}, nil)
}

// MountProject mounts an approved Actumfile project on the running hub.
func (c *Client) MountProject(path string, allowInsecureLocalRelay bool) (ProjectStatus, *errs.Error) {
	var got ProjectStatus
	e := c.call("POST", "/api/project/mount", mountProjectForm{Path: path, AllowInsecureLocalRelay: allowInsecureLocalRelay}, &got)
	return got, e
}

// UnmountProject unmounts the currently active Actumfile project on the running hub.
func (c *Client) UnmountProject() *errs.Error {
	return c.call("POST", "/api/project/unmount", nil, nil)
}

// ProjectStatus returns the active Actumfile project status, paired peers, and shared sessions.
func (c *Client) ProjectStatus() (ProjectOverview, *errs.Error) {
	var got ProjectOverview
	e := c.call("GET", "/api/project/status", nil, &got)
	return got, e
}

// UnpairProject revokes a teammate for the active Actumfile project.
func (c *Client) UnpairProject(name string) *errs.Error {
	return c.call("DELETE", "/api/project/peers/"+url.PathEscape(name), nil, nil)
}

// PairCreate generates a 15-minute single-use pairing code for the active project and role.
func (c *Client) PairCreate(role, asName string) (PairInvite, *errs.Error) {
	var got PairInvite
	e := c.call("POST", "/api/pair/create", pairCreateForm{Role: role, As: asName}, &got)
	return got, e
}

// PairWatch checks the current status of an inviter pairing.
func (c *Client) PairWatch(id string) (PairView, *errs.Error) {
	var got PairView
	e := c.call("GET", "/api/pair/"+url.PathEscape(id), nil, &got)
	return got, e
}

// PairConfirmInviter records the inviter's confirm or refuse decision.
func (c *Client) PairConfirmInviter(id, localName string, confirm bool) (PairView, *errs.Error) {
	var got PairView
	e := c.call("POST", "/api/pair/"+url.PathEscape(id)+"/confirm", pairConfirmInviterForm{LocalName: localName, Confirm: confirm}, &got)
	return got, e
}

// PairPropose initiates a sealed pairing proposal to the inviter's hub.
func (c *Client) PairPropose(ctx context.Context, code, asName, role string) (PairView, *errs.Error) {
	var got PairView
	e := c.callContext(ctx, "POST", "/api/pair/propose", pairProposeControlForm{Code: code, As: asName, Role: role}, &got)
	return got, e
}

// PairConfirmJoiner sends the joiner's confirm or refuse decision to the inviter.
func (c *Client) PairConfirmJoiner(ctx context.Context, id string, confirm bool) (PairView, *errs.Error) {
	var got PairView
	e := c.callContext(ctx, "POST", "/api/pair/"+url.PathEscape(id)+"/commit", pairCommitJoinerForm{Confirm: confirm}, &got)
	return got, e
}

// PairPollJoiner polls the inviter for the final pairing decision.
func (c *Client) PairPollJoiner(ctx context.Context, id string) (PairView, *errs.Error) {
	var got PairView
	e := c.callContext(ctx, "GET", "/api/pair/"+url.PathEscape(id)+"/poll", nil, &got)
	return got, e
}
