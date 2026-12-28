// Package config reads /etc/berth/config.toml and names the fixed paths.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Fixed paths on the server.
const (
	Path       = "/etc/berth/config.toml"
	KnownHosts = "/etc/berth/known_hosts"
	StateDir   = "/var/lib/berth"
	StateDB    = "/var/lib/berth/state.db"
	SocketDir  = "/run/berth"
	Socket     = "/run/berth/berth.sock"
	Binary     = "/usr/local/bin/berth"
)

// Default is the content of a new config file.
const Default = `# Berth configuration.

# Where new projects are checked out. Changing this affects only new
# projects; each existing project keeps its path.
projects_dir = "/srv/berth"
`

type Config struct {
	ProjectsDir string
}

// Load reads the config file. A missing file means the defaults.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Parse(nil)
	}
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

// Parse reads the small part of TOML that the config file uses: comments and
// lines of the form key = "value". A full TOML library can replace it without
// changing any file, should the config ever need more.
func Parse(data []byte) (Config, error) {
	c := Config{ProjectsDir: "/srv/berth"}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' ||
			strings.ContainsAny(value[1:len(value)-1], `"\`) {
			return Config{}, fmt.Errorf(`config line %d: expected key = "value"`, i+1)
		}
		value = value[1 : len(value)-1]
		switch key {
		case "projects_dir":
			if !filepath.IsAbs(value) || filepath.Clean(value) != value || value == "/" {
				return Config{}, fmt.Errorf("config line %d: projects_dir must be an absolute path without a trailing slash", i+1)
			}
			c.ProjectsDir = value
		default:
			return Config{}, fmt.Errorf("config line %d: unknown setting %q", i+1, key)
		}
	}
	return c, nil
}
