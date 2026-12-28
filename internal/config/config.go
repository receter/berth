// Package config reads /etc/berth/config.toml and names the fixed paths.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/receter/berth/internal/ids"
)

// Fixed paths and names on the server.
const (
	Path       = "/etc/berth/config.toml"
	KnownHosts = "/etc/berth/known_hosts"
	StateDir   = "/var/lib/berth"
	SocketDir  = "/run/berth"
	Socket     = "/run/berth/berth.sock"
	Binary     = "/usr/local/bin/berth"
	// GitUser fetches code and owns the checkouts.
	GitUser = "berth-git"
	// McpUser runs the MCP server when an agent connects over SSH. Its home
	// and the list of keys that may connect belong to root, so the user
	// cannot change them.
	McpUser           = "berth-mcp"
	McpHome           = "/var/lib/berth/mcp-home"
	McpAuthorizedKeys = McpHome + "/.ssh/authorized_keys"
)

// Default is the content of a new config file.
const Default = `# Berth configuration. The worker reads this file whenever it needs a
# setting, so changes need no restart.

# Where new deployments are checked out. Existing ones keep their path.
projects_dir = "/srv/berth"

# The domain suggested for new deployments: a repo named "shop" is offered
# "shop.<default_domain>". Empty means no suggestion.
default_domain = ""
`

type Config struct {
	ProjectsDir   string
	DefaultDomain string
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
		case "default_domain":
			if value != "" {
				if _, err := ids.ParseHostname(value); err != nil {
					return Config{}, fmt.Errorf(`config line %d: default_domain must be a domain such as "example.com", or empty`, i+1)
				}
			}
			c.DefaultDomain = value
		default:
			return Config{}, fmt.Errorf("config line %d: unknown setting %q", i+1, key)
		}
	}
	return c, nil
}

// Set changes one setting in the config file and keeps the rest of the
// file, comments included. Nothing is written unless the result parses.
func Set(path, key, value string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	line := fmt.Sprintf("%s = %q", key, value)
	var lines []string
	replaced := false
	for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if k, _, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == key {
			if !replaced {
				lines = append(lines, line)
				replaced = true
			}
			continue
		}
		lines = append(lines, l)
	}
	if !replaced {
		lines = append(lines, line)
	}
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
