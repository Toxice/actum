package interp

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain drops the shell's keys and settings: the real environment wins over a test's .env and fakes.
func TestMain(m *testing.M) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "ACTUM_MODEL", "ACTUM_TOKEN", "ACTUM_A2A_TOKEN", "ACTUM_DATA_DIR"} {
		os.Unsetenv(k)
	}
	// READ, WRITE and ASK look at the hub folder: never the real one
	os.Setenv("ACTUM_HUB_DIR", filepath.Join(os.TempDir(), "actum-test-no-hub"))
	os.Exit(m.Run())
}
