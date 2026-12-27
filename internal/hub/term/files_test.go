package term

import (
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/files"
	"github.com/toxice/actum/internal/hub"
)

func TestPendingSendTransportChoiceInTerminal(t *testing.T) {
	f := &fake{
		state: hub.State{
			Sessions: []hub.Session{
				{ID: "claude:a1", Agent: "Claude Code", Name: "backend", Status: "idle"},
			},
			PendingSends: []hub.PendingSend{
				{
					ID:            "ps_tier1",
					From:          "backend",
					To:            "bob/reviewer",
					Person:        "bob",
					Text:          "review design.pdf",
					CanNative:     true,
					HasWarning:    false,
					SuggestedRepo: "alice/app",
					HasGHCLI:      true,
					CreatedAt:     at,
					Files: []hub.PendingFile{
						{Name: "design.pdf", Size: 2 << 20, SHA256: "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789", MediaType: "application/pdf", Tier: files.TierStandard},
					},
				},
			},
		},
	}

	m := &model{c: f, color: true, w: 100, h: 30, now: func() time.Time { return at }}
	load(m, f)

	// Header badge counts pending file send and callout renders file metadata & native/GitHub options.
	has(t, m, "1 pending", "design.pdf", "application/pdf", "Actum", "GitHub")

	// Toggle remember (r) and pick native (n).
	send(t, m, "r", "n")
	if len(f.calls) != 1 || !strings.Contains(f.calls[0], "choose ps_tier1 native remember=true") {
		t.Fatalf("expected choose native remember=true, got calls=%v", f.calls)
	}
}

func TestPendingSendGitHubCreateNewRepoAndTier2NoRemember(t *testing.T) {
	f := &fake{
		state: hub.State{
			Sessions: []hub.Session{
				{ID: "claude:a1", Agent: "Claude Code", Name: "backend", Status: "idle"},
			},
			PendingSends: []hub.PendingSend{
				{
					ID:         "ps_tier2",
					From:       "backend",
					To:         "bob/reviewer",
					Person:     "bob",
					Text:       "send archive",
					CanNative:  false,
					HasWarning: true,
					HasGHCLI:   true,
					CreatedAt:  at,
					Files: []hub.PendingFile{
						{Name: "release.zip", Size: 40 << 20, SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", MediaType: "application/zip", Tier: files.TierWarning, Warning: "Archive file; inspect contents after download"},
					},
				},
			},
		},
	}

	m := &model{c: f, color: true, w: 100, h: 30, now: func() time.Time { return at }}
	load(m, f)

	// Tier 2 warning shown, and `r` MUST NOT enable remember on Tier 2!
	has(t, m, "release.zip", "Archive file")
	send(t, m, "r", "g", "o")
	// In create-new-repo prompt, press enter to accept default repo name.
	send(t, m, "enter")

	if len(f.calls) != 1 || !strings.Contains(f.calls[0], "choose ps_tier2 github create=true") || strings.Contains(f.calls[0], "remember=true") {
		t.Fatalf("expected github create_repo without remember on Tier 2, got calls=%v", f.calls)
	}
}

func TestReceiverApprovalBoxShowsAttachmentMetadataAndWarning(t *testing.T) {
	f := &fake{
		state: hub.State{
			Sessions: []hub.Session{
				{ID: "claude:b1", Agent: "Claude Code", Name: "reviewer", Status: "idle"},
			},
			Talks: []hub.Talk{
				{
					ID:    "t1",
					A:     "alice/backend",
					B:     "reviewer",
					State: "asked",
					Messages: []hub.Message{
						{
							ID:    "m1",
							From:  "alice/backend",
							Text:  "check deploy.sh",
							At:    at,
							State: "held",
							Attachments: []files.FileRef{
								{
									ID:        "tr_12345678",
									Name:      "deploy.sh",
									Size:      2048,
									SHA256:    "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff",
									MediaType: "text/x-shellscript",
									Tier:      files.TierWarning,
									Warning:   "Executable script; saved non-executable (0600)",
									Transport: "relay",
								},
							},
						},
					},
				},
			},
		},
	}

	m := &model{c: f, color: true, w: 100, h: 30, now: func() time.Time { return at }}
	load(m, f)

	has(t, m, "deploy.sh", "112233445566", "Executable script")
}
