// Package ids holds the input types that end up in file paths, command
// arguments and config files. Their fields are unexported, so the only way to
// get a non-empty value is through a Parse function.
package ids

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// URLHost takes a URL as people paste it and returns the hostname in it.
// Hostnames ignore case, so it is lowered. The result is not validated;
// ParseHostname does that.
func URLHost(url string) string {
	s := strings.ToLower(strings.TrimSpace(url))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	return strings.TrimSuffix(s, "/")
}

// Hostname is the address of a deployment, such as "isdf.spacequests.io". It
// identifies the deployment and names its folder and nginx config.
type Hostname struct{ s string }

var labelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// MaxHostname is the longest hostname Berth accepts. nginx keeps the names
// of its sites in a table whose entries hold 46 characters at the default
// size, which is the one Ubuntu ships. One longer name makes "nginx -t" fail
// as soon as a second site exists. Measured with nginx 1.24 on Ubuntu 24.04.
const MaxHostname = 46

func ParseHostname(s string) (Hostname, error) {
	bad := errors.New(`invalid URL: give the full lowercase hostname, such as "app.example.com"`)
	if len(s) > 253 {
		return Hostname{}, bad
	}
	if len(s) > MaxHostname {
		if _, err := parseHostname(s, bad); err != nil {
			return Hostname{}, err
		}
		return Hostname{}, fmt.Errorf("invalid URL: the hostname has %d characters, and nginx takes at most %d; use a shorter one", len(s), MaxHostname)
	}
	return parseHostname(s, bad)
}

func parseHostname(s string, bad error) (Hostname, error) {
	if strings.Contains(s, "_") {
		// The most likely mistake, so say what to do about it.
		if fixed, err := parseHostname(strings.ReplaceAll(s, "_", "-"), bad); err == nil {
			return Hostname{}, fmt.Errorf("invalid URL: Let's Encrypt does not issue certificates for names with an underscore; use %q instead", fixed)
		}
		return Hostname{}, bad
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return Hostname{}, bad
	}
	for _, l := range labels {
		if !labelRE.MatchString(l) {
			return Hostname{}, bad
		}
	}
	// A top-level label without a letter would make this an IP address.
	if !strings.ContainsAny(labels[len(labels)-1], "abcdefghijklmnopqrstuvwxyz") {
		return Hostname{}, bad
	}
	return Hostname{s}, nil
}

func (h Hostname) String() string { return h.s }

// Repo is a repository on GitHub, given as "owner/name".
type Repo struct{ owner, name string }

var repoRE = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9._-]{1,100})$`)

// ValidOwner tells whether s can be a user or organization on GitHub, the
// part of a repo before the slash.
func ValidOwner(s string) bool {
	_, err := ParseRepo(s + "/x")
	return err == nil
}

func ParseRepo(s string) (Repo, error) {
	bad := errors.New(`invalid repo: give it as "owner/name", as on GitHub`)
	m := repoRE.FindStringSubmatch(s)
	if m == nil || m[2] == "." || m[2] == ".." || strings.HasSuffix(m[2], ".git") {
		return Repo{}, bad
	}
	return Repo{owner: m[1], name: m[2]}, nil
}

func (r Repo) String() string {
	if r.name == "" {
		return ""
	}
	return r.owner + "/" + r.name
}

// Owner is the part before the slash: a user or organization on GitHub.
func (r Repo) Owner() string { return r.owner }

// SSH is the address git fetches from.
func (r Repo) SSH() string { return "git@github.com:" + r.String() + ".git" }

// KeysURL is the GitHub page where deploy keys are added.
func (r Repo) KeysURL() string { return "https://github.com/" + r.String() + "/settings/keys" }

// Branch is a branch name.
type Branch struct{ s string }

var branchRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

func ParseBranch(s string) (Branch, error) {
	if !branchRE.MatchString(s) || strings.Contains(s, "..") || strings.Contains(s, "//") ||
		strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") {
		return Branch{}, errors.New(`invalid branch: give a plain branch name, such as "main"`)
	}
	return Branch{s}, nil
}

func (b Branch) String() string { return b.s }

// Ref is the full name git uses, so a tag of the same name is never taken
// for the branch.
func (b Branch) Ref() string { return "refs/heads/" + b.s }

// Project is a Compose project name. Compose names a deployment's
// containers, networks and volumes after it.
type Project struct{ s string }

var projectRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,259}$`)

func ParseProject(s string) (Project, error) {
	if !projectRE.MatchString(s) {
		return Project{}, errors.New("invalid Compose project name")
	}
	return Project{s}, nil
}

// ProjectFor makes the project name for a hostname: its dots become
// hyphens, as in "isdf-spacequests-io". Two hostnames can end up the same
// that way, so from n = 2 on the number is added.
func ProjectFor(h Hostname, n int) Project {
	s := strings.ReplaceAll(h.s, ".", "-")
	if n > 1 {
		s += "-" + strconv.Itoa(n)
	}
	return Project{s}
}

func (p Project) String() string { return p.s }
