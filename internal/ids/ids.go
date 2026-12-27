// Package ids holds the input types that end up in file paths, user names and
// command arguments. Their fields are unexported, so the only way to get a
// non-empty value is through a Parse function.
package ids

import (
	"errors"
	"regexp"
	"strings"
)

// Name is a project name. It is also the Compose project name and the prefix
// of the deploy user, "<name>-deploy", which Linux limits to 32 characters.
type Name struct{ s string }

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

func ParseName(s string) (Name, error) {
	if !nameRE.MatchString(s) {
		return Name{}, errors.New("invalid project name: use 2–24 lowercase letters, digits or hyphens, starting with a letter")
	}
	return Name{s}, nil
}

func (n Name) String() string { return n.s }

// DeployUser is the system user that owns the project folder and runs git.
func (n Name) DeployUser() string { return n.s + "-deploy" }

// Hostname is the full public address of a project, such as
// "troopers.spacequests.io".
type Hostname struct{ s string }

var labelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func ParseHostname(s string) (Hostname, error) {
	bad := errors.New(`invalid hostname: give the full lowercase address, such as "app.example.com"`)
	if len(s) > 253 {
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

// Under reports whether h is the domain itself or exactly one level below
// it, which is what one wildcard DNS record covers.
func (h Hostname) Under(domain Hostname) bool {
	if h.s == domain.s {
		return true
	}
	sub, ok := strings.CutSuffix(h.s, "."+domain.s)
	return ok && sub != "" && !strings.Contains(sub, ".")
}

// Repo is an SSH address on GitHub, such as "git@github.com:owner/repo.git".
type Repo struct{ s, slug string }

var repoRE = regexp.MustCompile(`^git@github\.com:([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9._-]{1,100})$`)

func ParseRepo(s string) (Repo, error) {
	bad := errors.New(`invalid repo: give a GitHub SSH address, such as "git@github.com:owner/repo.git"`)
	m := repoRE.FindStringSubmatch(s)
	if m == nil {
		return Repo{}, bad
	}
	name := strings.TrimSuffix(m[2], ".git")
	if name == "" || name == "." || name == ".." {
		return Repo{}, bad
	}
	return Repo{s: s, slug: m[1] + "/" + name}, nil
}

func (r Repo) String() string { return r.s }

// Slug is the "owner/repo" form that the gh command line expects.
func (r Repo) Slug() string { return r.slug }
