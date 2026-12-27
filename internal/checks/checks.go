// Package checks holds the repo rules. The server runs them on every deploy
// and "berth check" runs the same code on a dev machine.
//
// The rules read the output of "docker compose config --format json". That
// output contains resolved secrets, so nothing here logs it, and the only
// things copied from it into a message are service names and container
// port numbers.
package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

// PlaceholderPort stands in for APP_PORT when checking on a dev machine.
const PlaceholderPort = 20999

// Repo is everything the rules look at.
type Repo struct {
	// ComposeConfig is the output of "docker compose config --format json".
	ComposeConfig []byte
	// AppPort is the value APP_PORT had when ComposeConfig was produced.
	AppPort int
	// Dockerignore is the content of .dockerignore, or nil if there is none.
	Dockerignore []byte
	// EnvTracked says whether .env is committed to git.
	EnvTracked bool
}

type model struct {
	Services map[string]struct {
		Build       json.RawMessage `json:"build"`
		NetworkMode string          `json:"network_mode"`
		Restart     string          `json:"restart"`
		Ports       []struct {
			HostIP    string          `json:"host_ip"`
			Published json.RawMessage `json:"published"`
			Target    int             `json:"target"`
			Protocol  string          `json:"protocol"`
		} `json:"ports"`
	} `json:"services"`
}

// Problems returns the broken rules, or nothing if the repo may be deployed.
// The error is for a config that cannot be read at all; it never contains
// the config.
func (r Repo) Problems() ([]string, error) {
	var m model
	if err := json.Unmarshal(r.ComposeConfig, &m); err != nil {
		return nil, errors.New("could not read the output of docker compose config")
	}
	if len(m.Services) == 0 {
		return []string{"compose.yml defines no services"}, nil
	}
	names := make([]string, 0, len(m.Services))
	for name := range m.Services {
		names = append(names, name)
	}
	sort.Strings(names)

	var problems []string
	appPort := strconv.Itoa(r.AppPort)
	appPorts, builds := 0, false
	for _, name := range names {
		s := m.Services[name]
		if len(s.Build) > 0 && string(s.Build) != "null" {
			builds = true
		}
		if s.NetworkMode == "host" {
			problems = append(problems, fmt.Sprintf(
				"service %q uses network_mode: host, which puts all its ports on the internet; publish ports on 127.0.0.1 instead", name))
		}
		switch s.Restart {
		case "unless-stopped", "always", "no":
			// "no" must be written out. It marks a one-off job, such as a
			// migration, that is meant to exit.
		case "":
			problems = append(problems, fmt.Sprintf(
				`service %q has no restart policy, so it would stay down after a reboot; add "restart: unless-stopped" (or restart: "no" for a one-off job)`, name))
		default:
			problems = append(problems, fmt.Sprintf(
				`service %q has a restart policy that does not survive a reboot; use "unless-stopped" or "always" (or "no" for a one-off job)`, name))
		}
		for _, p := range s.Ports {
			published := strings.Trim(string(p.Published), `"`)
			if p.HostIP != "127.0.0.1" {
				where := "all network interfaces"
				if p.HostIP != "" {
					where = "an address other than 127.0.0.1"
				}
				problems = append(problems, fmt.Sprintf(
					`service %q publishes container port %d on %s; Docker bypasses the firewall, so bind it to 127.0.0.1, as in "127.0.0.1:<host port>:%d"`,
					name, p.Target, where, p.Target))
			}
			if published == appPort {
				appPorts++
				if p.Protocol != "" && p.Protocol != "tcp" {
					problems = append(problems, fmt.Sprintf("service %q publishes ${APP_PORT} with a protocol other than TCP", name))
				}
			}
		}
	}
	if appPorts != 1 {
		problems = append(problems, fmt.Sprintf(
			`exactly one published port must use APP_PORT, as in "127.0.0.1:${APP_PORT}:3000"; found %d`, appPorts))
	}
	if r.EnvTracked {
		problems = append(problems, ".env is committed to git; remove it with \"git rm --cached .env\" and add it to .gitignore")
	}
	if builds && !DockerignoreExcludesEnv(r.Dockerignore) {
		problems = append(problems, ".dockerignore must list .env, so secrets stay out of images")
	}
	return problems, nil
}

// DockerignoreExcludesEnv reports whether a .dockerignore file keeps the
// top-level .env out of the build. As in Docker, the last matching line wins
// and a leading "!" brings a file back in.
func DockerignoreExcludesEnv(data []byte) bool {
	excluded := false
	for _, line := range strings.Split(string(data), "\n") {
		p := strings.TrimSpace(line)
		if p == "" || strings.HasPrefix(p, "#") {
			continue
		}
		negated := strings.HasPrefix(p, "!")
		if negated {
			p = strings.TrimSpace(p[1:])
		}
		p = strings.TrimPrefix(path.Clean(p), "/")
		for strings.HasPrefix(p, "**/") {
			p = p[3:]
		}
		if p == "**" {
			p = "*"
		}
		if ok, _ := path.Match(p, ".env"); ok {
			excluded = !negated
		}
	}
	return excluded
}
