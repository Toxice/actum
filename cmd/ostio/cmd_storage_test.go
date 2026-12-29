package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStorageAndSendHelpStdoutExitZero(t *testing.T) {
	for _, cmd := range []string{"storage", "send"} {
		for _, argv := range [][]string{{cmd, "--help"}, {cmd, "-h"}, {"help", cmd}} {
			var out, errOut bytes.Buffer
			code := realMain(argv, &out, &errOut)
			if code != 0 {
				t.Errorf("%v: exit %d, stderr=%q", argv, code, errOut.String())
			}
			if !strings.Contains(out.String(), "ostio "+cmd) || errOut.Len() != 0 {
				t.Errorf("%v: stdout=%q stderr=%q", argv, out.String(), errOut.String())
			}
		}
	}
}

func TestStorageInAgentEnforcementAndList(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "sess-test-123")
	t.Setenv("OSTIO_HUB_DIR", filepath.Join(t.TempDir(), "hub"))

	blocked := [][]string{
		{"storage", "add", "github", "--repo", "alice/drops"},
		{"storage", "add", "s3", "--name", "r2", "--endpoint", "https://r2.example", "--bucket", "b"},
		{"storage", "remove", "team_gh"},
	}
	for _, argv := range blocked {
		var out, errOut bytes.Buffer
		code := realMain(argv, &out, &errOut)
		if code != 1 || !strings.Contains(errOut.String(), "agent_session") {
			t.Errorf("%v inside agent: code=%d stderr=%q", argv, code, errOut.String())
		}
	}

	// `ostio storage list` is read-only and MUST NOT fail with agent_session.
	var out, errOut bytes.Buffer
	code := realMain([]string{"storage", "list"}, &out, &errOut)
	if code != 0 || strings.Contains(errOut.String(), "agent_session") {
		t.Errorf("storage list inside agent: code=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
}

func TestParseSendArgsFilesViaAndLiteralDashes(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantTo    string
		wantText  string
		wantFiles []string
		wantVia   string
		wantStdin bool
		wantHelp  bool
		wantErr   bool
	}{
		{
			name:     "help",
			args:     []string{"--help"},
			wantHelp: true,
		},
		{
			name:     "plain text with literal dash",
			args:     []string{"bob/reviewer", "check", "-v", "output"},
			wantTo:   "bob/reviewer",
			wantText: "check -v output",
		},
		{
			name:      "repeatable files before target and caption",
			args:      []string{"--file", "a.pdf", "--file=b.png", "--via", "team_gh", "bob/reviewer", "please", "review"},
			wantTo:    "bob/reviewer",
			wantText:  "please review",
			wantFiles: []string{"a.pdf", "b.png"},
			wantVia:   "team_gh",
		},
		{
			name:      "files after target with no text does not block on stdin",
			args:      []string{"bob/reviewer", "--file", "report.pdf"},
			wantTo:    "bob/reviewer",
			wantText:  "",
			wantFiles: []string{"report.pdf"},
			wantStdin: false,
		},
		{
			name:      "no files and no text reads stdin",
			args:      []string{"bob/reviewer"},
			wantTo:    "bob/reviewer",
			wantStdin: true,
		},
		{
			name:      "files with explicit dash reads stdin caption",
			args:      []string{"bob/reviewer", "--file", "report.pdf", "-"},
			wantTo:    "bob/reviewer",
			wantFiles: []string{"report.pdf"},
			wantStdin: true,
		},
		{
			name:    "missing file value",
			args:    []string{"bob/reviewer", "--file"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, help, errMsg := parseSendArgs(tc.args)
			if help != tc.wantHelp {
				t.Fatalf("help = %v, want %v", help, tc.wantHelp)
			}
			if tc.wantHelp {
				return
			}
			if (errMsg != "") != tc.wantErr {
				t.Fatalf("errMsg = %q, wantErr = %v", errMsg, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got.to != tc.wantTo || got.text != tc.wantText || !slices.Equal(got.files, tc.wantFiles) || got.via != tc.wantVia || got.readStdin != tc.wantStdin {
				t.Fatalf("got %+v, want to=%q text=%q files=%v via=%q stdin=%v", got, tc.wantTo, tc.wantText, tc.wantFiles, tc.wantVia, tc.wantStdin)
			}
		})
	}
}
