package host

import "github.com/toxice/ostio-cli/internal/disk"

// LoadDotEnv is disk.LoadDotEnv.
func LoadDotEnv(path string) (map[string]string, error) { return disk.LoadDotEnv(path) }
