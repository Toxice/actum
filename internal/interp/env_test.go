package interp

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain drops the shell's keys and settings: the real environment wins over a test's .env and fakes.
func TestMain(m *testing.M) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OSTIO_MODEL", "OSTIO_TOKEN", "OSTIO_A2A_TOKEN", "OSTIO_DATA_DIR"} {
		os.Unsetenv(k)
	}
	// READ, WRITE and ASK look at the hub folder: never the real one
	os.Setenv("OSTIO_HUB_DIR", filepath.Join(os.TempDir(), "ostio-test-no-hub"))
	os.Exit(m.Run())
}
