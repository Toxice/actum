package host

import (
	"bufio"
	"os"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
)

// LoadDotEnv reads KEY=value lines. `#` starts a comment line, `export ` is allowed, values may be quoted.
// A missing file is not an error: it gives an empty map.
func LoadDotEnv(path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, dotEnvErr(path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for first := true; sc.Scan(); first = false {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" {
			continue
		}
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		out[k] = v
	}
	if err := sc.Err(); err != nil {
		return nil, dotEnvErr(path, err)
	}
	return out, nil
}

func dotEnvErr(path string, err error) *errs.Error {
	return errs.New("internal_error", "cannot read "+path+": "+err.Error(), "check that .env is a readable text file, or delete it")
}
