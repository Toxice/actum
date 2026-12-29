package hub

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/ostiofile"
	"github.com/toxice/ostio-cli/internal/relay"
)

// ProjectStatus is a snapshot of the currently mounted Ostiofile project (if any).
type ProjectStatus struct {
	Active     bool        `json:"active"`
	ID         string      `json:"id,omitempty"`
	Name       string      `json:"name,omitempty"`
	Root       string      `json:"root,omitempty"`
	Path       string      `json:"path,omitempty"`
	Digest     string      `json:"digest,omitempty"`
	Mode       string      `json:"mode,omitempty"`
	RelayURL   string      `json:"relay_url,omitempty"`
	RelayState relay.State `json:"relay_state,omitempty"`
	RelayError string      `json:"relay_error,omitempty"`
	Agents     []Agent     `json:"agents,omitempty"`
}

type mountedProject struct {
	manifest   *ostiofile.Manifest
	prevFiles  []string
	mailbox    *relay.Mailbox
	mbCancel   context.CancelFunc
	mbDone     chan struct{}
	relayState relay.State
	relayError string
}

// SetRelaySender injects a custom relay.Sender (for in-memory tests per ADR-0002).
func (h *Hub) SetRelaySender(s relay.Sender) {
	h.projMu.Lock()
	h.relaySender = s
	h.projMu.Unlock()
}

func (h *Hub) activeProjectID() string {
	h.projMu.Lock()
	defer h.projMu.Unlock()
	if h.proj == nil {
		return ""
	}
	return h.proj.manifest.ID
}

func (h *Hub) activeManifest() *ostiofile.Manifest {
	h.projMu.Lock()
	defer h.projMu.Unlock()
	if h.proj == nil {
		return nil
	}
	return h.proj.manifest
}

// ActiveProject returns a snapshot of the currently mounted Ostiofile project.
func (h *Hub) ActiveProject() ProjectStatus {
	h.projMu.Lock()
	p := h.proj
	var st ProjectStatus
	if p != nil {
		st = ProjectStatus{
			Active:     true,
			ID:         p.manifest.ID,
			Name:       p.manifest.File.Project.Name,
			Root:       p.manifest.Root,
			Path:       p.manifest.Path,
			Digest:     p.manifest.Digest,
			Mode:       p.manifest.File.Transport.Mode,
			RelayURL:   p.manifest.File.Transport.Relay,
			RelayState: p.relayState,
			RelayError: p.relayError,
		}
	}
	h.projMu.Unlock()
	if st.Active && h.agents != nil {
		st.Agents = h.agents.List()
	}
	return st
}

// MountProject activates one approved Ostiofile project on the hub.
// It refuses with project_already_active if another Ostiofile project is currently mounted.
func (h *Hub) MountProject(ctx context.Context, m *ostiofile.Manifest) *errs.Error {
	if m == nil || m.File == nil {
		return errs.New("validation_error", "cannot mount an empty manifest", "load a valid Ostiofile first")
	}

	h.projMu.Lock()
	if h.proj != nil {
		activeName := h.proj.manifest.File.Project.Name
		h.projMu.Unlock()
		return errs.New("project_already_active",
			"project "+activeName+" is already active on this hub",
			"stop the other ostio up session (Ctrl+C) before mounting "+m.File.Project.Name)
	}

	// Collect agent .act files (skipping library files without a server block).
	var agentFiles []string
	for _, a := range m.Acts {
		if a.Agent != "" {
			agentFiles = append(agentFiles, filepath.Join(m.Root, filepath.FromSlash(a.Rel)))
		}
	}

	// Sync all paired peers in this project against the manifest's roles (preserving local downgrades).
	for _, role := range m.File.Roles {
		if _, e := h.book.SyncRole(m.ID, role.Name, role.Allow, role.PerHour); e != nil {
			h.projMu.Unlock()
			return e
		}
	}

	var prevFiles []string
	if h.agents != nil {
		prevFiles = h.agents.Replace(agentFiles)
	}

	mp := &mountedProject{
		manifest:   m,
		prevFiles:  prevFiles,
		relayState: relay.StateDisconnected,
	}

	// Start blind relay mailbox when in relay mode.
	if m.File.Transport.Mode == ostiofile.ModeRelay {
		d := h.ensureDoorLocked()
		mbCfg := relay.MailboxConfig{
			RelayURL: m.File.Transport.Relay,
			Key:      h.seal,
			Handler:  d,
			Now:      h.now,
			OnStatus: func(st relay.Status) {
				h.projMu.Lock()
				if h.proj == mp {
					mp.relayState = st.State
					mp.relayError = st.LastError
				}
				h.projMu.Unlock()
			},
		}
		mb, e := relay.NewMailbox(mbCfg)
		if e != nil {
			if h.agents != nil {
				h.agents.Replace(prevFiles)
			}
			h.projMu.Unlock()
			return e
		}
		mbCtx, mbCancel := context.WithCancel(ctx)
		mbDone := make(chan struct{})
		mp.mailbox = mb
		mp.mbCancel = mbCancel
		mp.mbDone = mbDone
		mp.relayState = relay.StateConnecting
		go func() {
			defer close(mbDone)
			_ = mb.Run(mbCtx)
		}()
	}

	h.proj = mp
	h.projMu.Unlock()

	h.refreshAutoExpose()
	h.wakeMeet()
	return nil
}

// UnmountProject detaches the blind relay mailbox, restores previous non-project agents, stops project meet
// loops, and clears active project state without erasing saved peer permissions or approvals.
func (h *Hub) UnmountProject() *errs.Error {
	h.projMu.Lock()
	mp := h.proj
	if mp == nil {
		h.projMu.Unlock()
		return nil
	}
	h.proj = nil
	h.projMu.Unlock()

	if h.talks != nil {
		h.talks.SetAutoExpose(nil)
	}
	if mp.mbCancel != nil {
		mp.mbCancel()
		if mp.mbDone != nil {
			<-mp.mbDone
		}
	}
	if h.agents != nil {
		h.agents.Replace(mp.prevFiles)
	}
	h.wakeMeet()
	return nil
}

// refreshAutoExpose builds an immutable lock-free exposure table for the active project and installs it on Talks.
// Call this whenever a project mounts/unmounts or project peers change.
func (h *Hub) refreshAutoExpose() {
	if h.talks == nil {
		return
	}
	m := h.activeManifest()
	if m == nil {
		h.talks.SetAutoExpose(nil)
		return
	}
	roleSessions := make(map[string][]string, len(m.File.Roles))
	for _, r := range m.File.Roles {
		roleSessions[r.Name] = slices.Clone(r.Sessions)
	}
	peerSlots := map[string][]string{}
	for _, c := range h.book.ConnectionsFor(m.ID) {
		if c.Paused || c.Role == "" {
			continue
		}
		if slots := roleSessions[c.Role]; len(slots) > 0 {
			peerSlots[c.Name] = slots
		}
	}
	root := m.Root
	h.talks.SetAutoExpose(func(person string, s Session) bool {
		slots := peerSlots[person]
		if len(slots) == 0 || s.Folder == "" {
			return false
		}
		if !slices.Contains(slots, s.Name) {
			return false
		}
		return folderUnderRoot(root, s.Folder)
	})
}

func folderUnderRoot(root, folder string) bool {
	if root == "" || folder == "" {
		return false
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	r := filepath.Clean(root)
	f := filepath.Clean(abs)
	if runtime.GOOS == "windows" {
		r = strings.ToLower(r)
		f = strings.ToLower(f)
	}
	rel, err := filepath.Rel(r, f)
	if err != nil || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (h *Hub) wakeMeet() {
	h.meetWakeOnce.Do(func() { h.meetWake = make(chan struct{}, 1) })
	select {
	case h.meetWake <- struct{}{}:
	default:
	}
}

func (h *Hub) ensureDoorLocked() *door {
	if h.doorInst == nil {
		h.doorInst = &door{Hub: h, held: map[string]int{}}
	}
	return h.doorInst
}

func (h *Hub) ensureDoor() *door {
	h.projMu.Lock()
	defer h.projMu.Unlock()
	return h.ensureDoorLocked()
}

// ProjectPeer summarizes one teammate paired in the active Ostiofile project.
type ProjectPeer struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Paused  bool   `json:"paused,omitempty"`
	Online  bool   `json:"online"`
	PerHour int    `json:"per_hour"`
	Actions int    `json:"actions"`
}

// ProjectOverview combines the active project status with its paired peers and shared sessions.
type ProjectOverview struct {
	ProjectStatus
	Peers    []ProjectPeer  `json:"peers,omitempty"`
	Sessions []Session      `json:"sessions,omitempty"`
	Remote   []RemotePerson `json:"remote,omitempty"`
}

// ProjectOverview returns the full status view used by `ostio status` and GET /api/project/status.
func (h *Hub) ProjectOverview() ProjectOverview {
	ov := ProjectOverview{ProjectStatus: h.ActiveProject()}
	if h.talks != nil {
		ov.Sessions, _ = h.talks.Snapshot()
		ov.Remote = h.talks.People()
	}
	onlineBy := map[string]bool{}
	for _, rp := range ov.Remote {
		if rp.Online {
			onlineBy[rp.Name] = true
		}
	}
	if ov.Active {
		for _, c := range h.book.ConnectionsFor(ov.ID) {
			ov.Peers = append(ov.Peers, ProjectPeer{
				Name:    c.Name,
				Role:    c.Role,
				Paused:  c.Paused,
				Online:  onlineBy[c.Name],
				PerHour: c.PerHour,
				Actions: len(c.Allowed),
			})
		}
	}
	return ov
}

// DoorSealedHandler exposes the door's sealed handler for relay wiring and tests.
func (h *Hub) DoorSealedHandler() relay.EnvelopeHandler {
	return h.ensureDoor()
}
