// Package state is what the worker remembers: the deployments, their ports,
// each one's last deploy and the two settings, in one JSON file, plus an
// audit log with one line per action. Only the worker reads and writes them. The data is small,
// so every change rewrites the whole file.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
)

// Ports that deployments are given on 127.0.0.1.
const (
	PortMin = 20000
	PortMax = 20999
)

var ErrNotFound = errors.New("not found")

// Deployment is one app at one URL.
type Deployment struct {
	Hostname   string  `json:"hostname"`
	Repo       string  `json:"repo"`
	Branch     string  `json:"branch"`
	Port       int     `json:"port"`
	Dir        string  `json:"dir"`     // its folder; the checkout is in Dir/repo
	Project    string  `json:"project"` // the Compose project name
	PublicKey  string  `json:"public_key"`
	LiveCommit string  `json:"live_commit"`      // the commit of the containers that were last started
	Deploy     *Deploy `json:"deploy,omitempty"` // the most recent deploy
	// Redirects are the other hostnames that send visitors to this one.
	Redirects []string `json:"redirects,omitempty"`
}

type Deploy struct {
	ID         int64    `json:"id"`
	Status     string   `json:"status"`
	Step       string   `json:"step"`
	Commit     string   `json:"commit"`
	Error      string   `json:"error"`
	Missing    []string `json:"missing,omitempty"` // .env names without a value, if that stopped the deploy
	Log        string   `json:"log"`               // the end of the output, already masked
	StartedAt  string   `json:"started_at"`
	FinishedAt string   `json:"finished_at"`
}

type file struct {
	// DefaultDomain is suggested for new deployments: a repo named "shop"
	// is offered "shop.<default domain>". Empty means no suggestion.
	DefaultDomain string `json:"default_domain"`
	// AllowedOwners are the GitHub users and organizations whose repos an
	// agent may add deployments of.
	AllowedOwners []string               `json:"allowed_owners"`
	LastDeployID  int64                  `json:"last_deploy_id"`
	Deployments   map[string]*Deployment `json:"deployments"`
}

type Store struct {
	mu        sync.Mutex
	statePath string
	auditPath string
	data      file
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// Open loads the state from a folder, or starts empty.
func Open(dir string) (*Store, error) {
	s := &Store{
		statePath: filepath.Join(dir, "state.json"),
		auditPath: filepath.Join(dir, "audit.log"),
		data:      file{Deployments: map[string]*Deployment{}},
	}
	data, err := os.ReadFile(s.statePath)
	if errors.Is(err, fs.ErrNotExist) {
		return s, s.save()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &s.data); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", s.statePath, err)
	}
	if s.data.Deployments == nil {
		s.data.Deployments = map[string]*Deployment{}
	}
	return s, nil
}

// save writes the state to a new file and renames it into place, so a crash
// leaves either the old state or the new one. Callers hold the lock.
func (s *Store) save() error {
	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.statePath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, s.statePath)
}

func clone(d *Deployment) Deployment {
	c := *d
	c.Redirects = append([]string(nil), d.Redirects...)
	if d.Deploy != nil {
		dp := *d.Deploy
		dp.Missing = append([]string{}, d.Deploy.Missing...)
		c.Deploy = &dp
	}
	return c
}

func (s *Store) DefaultDomain() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.DefaultDomain
}

// SetDefaultDomain saves the default domain. The caller has validated it.
func (s *Store) SetDefaultDomain(domain string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.DefaultDomain = domain
	return s.save()
}

func (s *Store) AllowedOwners() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.data.AllowedOwners...)
}

// SetAllowedOwners saves the list. The caller has validated it.
func (s *Store) SetAllowedOwners(owners []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.AllowedOwners = append([]string{}, owners...)
	return s.save()
}

// Deployment returns the deployment at a hostname, or ErrNotFound.
func (s *Store) Deployment(hostname string) (Deployment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.data.Deployments[hostname]
	if !ok {
		return Deployment{}, ErrNotFound
	}
	return clone(d), nil
}

// Deployments returns all deployments, sorted by hostname.
func (s *Store) Deployments() []Deployment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Deployment, 0, len(s.data.Deployments))
	for _, d := range s.data.Deployments {
		out = append(out, clone(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hostname < out[j].Hostname })
	return out
}

// Create saves a new deployment and gives it a free port and a Compose
// project name that no other deployment has.
func (s *Store) Create(host ids.Hostname, repo ids.Repo, branch ids.Branch, dir, publicKey string) (Deployment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Deployments[host.String()]; ok {
		return Deployment{}, fmt.Errorf("a deployment at %s already exists", host)
	}
	ports, projects := map[int]bool{}, map[string]bool{}
	for _, d := range s.data.Deployments {
		ports[d.Port] = true
		projects[d.Project] = true
	}
	port := PortMin
	for ports[port] {
		port++
	}
	if port > PortMax {
		return Deployment{}, fmt.Errorf("all ports from %d to %d are in use", PortMin, PortMax)
	}
	n := 1
	for projects[ids.ProjectFor(host, n).String()] {
		n++
	}
	d := &Deployment{
		Hostname: host.String(), Repo: repo.String(), Branch: branch.String(),
		Port: port, Dir: dir, Project: ids.ProjectFor(host, n).String(),
		PublicKey: publicKey,
	}
	s.data.Deployments[d.Hostname] = d
	if err := s.save(); err != nil {
		delete(s.data.Deployments, d.Hostname)
		return Deployment{}, err
	}
	return clone(d), nil
}

// update changes one deployment and saves.
func (s *Store) update(hostname string, change func(*Deployment)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.data.Deployments[hostname]
	if !ok {
		return ErrNotFound
	}
	change(d)
	return s.save()
}

func (s *Store) SetBranch(hostname string, branch ids.Branch) error {
	return s.update(hostname, func(d *Deployment) { d.Branch = branch.String() })
}

// SetRedirects saves the hostnames that redirect to a deployment. The caller
// has validated them and checked that no other deployment uses them.
func (s *Store) SetRedirects(hostname string, redirects []string) error {
	return s.update(hostname, func(d *Deployment) { d.Redirects = append([]string(nil), redirects...) })
}

func (s *Store) SetLiveCommit(hostname, commit string) error {
	return s.update(hostname, func(d *Deployment) { d.LiveCommit = commit })
}

// Delete forgets a deployment. The audit log keeps the record of it.
func (s *Store) Delete(hostname string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Deployments, hostname)
	return s.save()
}

// StartDeploy records a new running deploy and returns its ID.
func (s *Store) StartDeploy(hostname, step string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.data.Deployments[hostname]
	if !ok {
		return 0, ErrNotFound
	}
	s.data.LastDeployID++
	d.Deploy = &Deploy{ID: s.data.LastDeployID, Status: api.DeployRunning, Step: step, StartedAt: now()}
	return d.Deploy.ID, s.save()
}

func (s *Store) SetDeployStep(hostname, step string) error {
	return s.update(hostname, func(d *Deployment) {
		if d.Deploy != nil {
			d.Deploy.Step = step
		}
	})
}

func (s *Store) SetDeployCommit(hostname, commit string) error {
	return s.update(hostname, func(d *Deployment) {
		if d.Deploy != nil {
			d.Deploy.Commit = commit
		}
	})
}

// FinishDeploy saves the result. The log must already be masked.
func (s *Store) FinishDeploy(hostname, status, errText string, missing []string, log string) error {
	return s.update(hostname, func(d *Deployment) {
		if d.Deploy != nil {
			d.Deploy.Status, d.Deploy.Error, d.Deploy.Missing = status, errText, missing
			d.Deploy.Log, d.Deploy.FinishedAt = log, now()
		}
	})
}

// FailInterrupted marks deploys that were running when the worker stopped.
// It returns how many there were.
func (s *Store) FailInterrupted() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, d := range s.data.Deployments {
		if d.Deploy != nil && d.Deploy.Status == api.DeployRunning {
			d.Deploy.Status, d.Deploy.FinishedAt = api.DeployFailed, now()
			d.Deploy.Error = "interrupted: the worker stopped during this deploy"
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.save()
}

// Audit appends one action to the audit log. detail must never hold a
// secret value.
func (s *Store) Audit(source, action, target, result, detail string) error {
	line, err := json.Marshal(struct {
		At     string `json:"at"`
		Source string `json:"source"`
		Action string `json:"action"`
		Target string `json:"target"`
		Result string `json:"result"`
		Detail string `json:"detail,omitempty"`
	}{now(), source, action, target, result, detail})
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.auditPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
