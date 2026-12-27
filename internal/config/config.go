// Package config reads /etc/berth/config.toml and names the fixed paths.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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
	// LetsEncryptEmail is optional. Let's Encrypt uses it to reach the
	// account's owner; without it, certificates are requested with no
	// contact address.
	LetsEncryptEmail string
}

var emailRE = regexp.MustCompile(`^[A-Za-z0-9][^@\s"\\]*@[A-Za-z0-9][^@\s"\\]*\.[A-Za-z]{2,}$`)

// Set changes one setting in the config file and keeps the rest of the
// file, comments included. The result must still parse.
func Set(path, key, value string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if k, _, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			continue
		}
		lines = append(lines, line)
	}
	lines = append(lines, fmt.Sprintf("%s = %q", key, value))
	content := strings.TrimLeft(strings.Join(lines, "\n"), "\n") + "\n"
	if _, err := Parse([]byte(content)); err != nil {
		return err
	}
	tmp := path + ".berth-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
		case "letsencrypt_email":
			if len(value) > 254 || !emailRE.MatchString(value) {
				return Config{}, fmt.Errorf("config line %d: letsencrypt_email is not an email address", i+1)
			}
			c.LetsEncryptEmail = value
		default:
			return Config{}, fmt.Errorf("config line %d: unknown setting %q", i+1, key)
		}
	}
	return c, nil
}
