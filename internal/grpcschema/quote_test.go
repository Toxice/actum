package grpcschema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A .proto may not pull another kind of file in, and an error never quotes what was read.
func TestProtoImportsAndErrorsKeepContentOut(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"env import":    {"a.proto": "syntax = \"proto3\";\nimport \".env\";\n", ".env": "madeUpToken123=1"},
		"txt import":    {"a.proto": "syntax = \"proto3\";\nimport \"token.txt\";\n", "token.txt": "madeUpToken123"},
		"syntax error":  {"a.proto": "syntax = \"proto3\";\nimport \"b.proto\";\n", "b.proto": "madeUpToken123"},
		"unknown type":  {"a.proto": "syntax = \"proto3\";\nmessage M { madeUpToken123 f = 1; }\n"},
		"bad top level": {"a.proto": "madeUpToken123"},
	} {
		dir := t.TempDir()
		for f, text := range files {
			os.WriteFile(filepath.Join(dir, f), []byte(text), 0o644)
		}
		_, err := LoadProto(dir, "a.proto")
		if err == nil || strings.Contains(err.Message, "madeUpToken") {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.HasSuffix(name, "import") && !strings.Contains(err.Message, "does not end in .proto") {
			t.Errorf("%s: %s", name, err.Message)
		}
	}
}
