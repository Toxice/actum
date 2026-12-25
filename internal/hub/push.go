package hub

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Push is what the hub needs to write to an Antigravity session. Address and Token are secrets.
type Push struct{ Address, Token, Conversation string }

// not starting with "-", or agy would read it as a flag
var conversationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// good says whether the hub may use p: only toward this computer, or a session could send the hub's program elsewhere.
func (p Push) good() bool {
	address := p.Address
	if !strings.Contains(address, "://") {
		address = "//" + address
	}
	u, err := url.Parse(address)
	return err == nil && u.User == nil && loopback(u.Hostname()) && conversationID.MatchString(p.Conversation) &&
		p.Token != "" && !strings.ContainsRune(p.Token, 0)
}

// Agy is the program of Antigravity. On Windows only an .exe will do: cmd.exe, which runs a batch file, cuts a text
// at its first line break and reads commands in it.
func Agy() (string, error) {
	path, err := exec.LookPath("agy")
	if err != nil {
		return "", errors.New("the agy program of Antigravity is not installed")
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", errors.New("agy on the PATH is not an .exe (" + path + "), so ActumHub cannot use it: install Antigravity's own agy.exe")
	}
	return path, nil
}

// pushAntigravity writes text to a session with Antigravity's own program. Its output is dropped and the two secrets go
// only into its environment, so that no error can hold them.
func pushAntigravity(ctx context.Context, p Push, text string) error {
	agy, err := Agy()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, agy, "agentapi", "send-message", "--title=ActumHub", p.Conversation, text)
	cmd.Env = append(os.Environ(), "ANTIGRAVITY_LS_ADDRESS="+p.Address, "ANTIGRAVITY_CSRF_TOKEN="+p.Token)
	if cmd.Run() != nil {
		return errors.New("agy could not write to the session")
	}
	return nil
}
