package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
)

func parts(t *testing.T, hostname, repo, branch string) (ids.Hostname, ids.Repo, ids.Branch) {
	t.Helper()
	h, err1 := ids.ParseHostname(hostname)
	r, err2 := ids.ParseRepo(repo)
	b, err3 := ids.ParseBranch(branch)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	return h, r, b
}

func create(t *testing.T, s *Store, hostname, repo, branch string) Deployment {
	t.Helper()
	h, r, b := parts(t, hostname, repo, branch)
	d, err := s.Create(h, r, b, "/srv/berth/"+hostname, "ssh-ed25519 AAAA")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDeployments(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, "state.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("state.json mode = %v, %v; want 0600", st.Mode().Perm(), err)
	}

	prod := create(t, s, "isdf.spacequests.io", "receter/isdf", "main")
	dev := create(t, s, "isdf-dev.spacequests.io", "receter/isdf", "dev")
	if prod.Port != PortMin || dev.Port != PortMin+1 {
		t.Errorf("ports = %d, %d", prod.Port, dev.Port)
	}
	if prod.Project != "isdf-spacequests-io" || dev.Project != "isdf-dev-spacequests-io" {
		t.Errorf("projects = %q, %q", prod.Project, dev.Project)
	}
	// Two hostnames that turn into the same project name still get different ones.
	clash := create(t, s, "isdf.dev-spacequests.io", "receter/other", "main")
	if clash.Project != "isdf-dev-spacequests-io-2" {
		t.Errorf("clashing project = %q", clash.Project)
	}
	// A hostname is used once.
	h, r, b := parts(t, "isdf.spacequests.io", "receter/else", "main")
	if _, err := s.Create(h, r, b, "/x", "k"); err == nil {
		t.Error("the same hostname was created twice")
	}

	if _, err := s.Deployment("nope.example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown deployment: %v", err)
	}
	var names []string
	for _, d := range s.Deployments() {
		names = append(names, d.Hostname)
	}
	if want := []string{"isdf-dev.spacequests.io", "isdf.dev-spacequests.io", "isdf.spacequests.io"}; !reflect.DeepEqual(names, want) {
		t.Errorf("Deployments = %q", names)
	}

	newBranch, _ := ids.ParseBranch("staging")
	s.SetBranch(dev.Hostname, newBranch)
	s.SetLiveCommit(prod.Hostname, "abc123")
	if err := s.SetDefaultDomain("spacequests.io"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAllowedOwners([]string{"receter", "My-Org"}); err != nil {
		t.Fatal(err)
	}

	// Everything survives a restart of the worker.
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.DefaultDomain(); got != "spacequests.io" {
		t.Errorf("default domain after reopening = %q", got)
	}
	if got := s.AllowedOwners(); !reflect.DeepEqual(got, []string{"receter", "My-Org"}) {
		t.Errorf("allowed owners after reopening = %q", got)
	}
	if d, _ := s.Deployment(prod.Hostname); d.LiveCommit != "abc123" || d.Repo != "receter/isdf" || d.Dir != "/srv/berth/isdf.spacequests.io" {
		t.Errorf("after reopening: %+v", d)
	}
	if d, _ := s.Deployment(dev.Hostname); d.Branch != "staging" {
		t.Errorf("branch after reopening: %q", d.Branch)
	}

	// Deleting frees the port and the project name.
	if err := s.Delete(prod.Hostname); err != nil {
		t.Fatal(err)
	}
	again := create(t, s, "isdf.spacequests.io", "receter/isdf", "main")
	if again.Port != PortMin || again.Project != "isdf-spacequests-io" || again.LiveCommit != "" {
		t.Errorf("recreated deployment = %+v", again)
	}
}

func TestDeploys(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	a := create(t, s, "a.example.com", "o/a", "main")
	b := create(t, s, "b.example.com", "o/b", "main")

	if _, err := s.StartDeploy("nope.example.com", "fetch"); !errors.Is(err, ErrNotFound) {
		t.Errorf("deploy of an unknown deployment: %v", err)
	}
	first, _ := s.StartDeploy(a.Hostname, "fetch")
	s.FinishDeploy(a.Hostname, api.DeployFailed, "missing .env values", []string{"A", "B"}, "log")
	d, _ := s.Deployment(a.Hostname)
	if d.Deploy.ID != first || d.Deploy.Status != api.DeployFailed || !reflect.DeepEqual(d.Deploy.Missing, []string{"A", "B"}) || d.Deploy.Log != "log" || d.Deploy.FinishedAt == "" {
		t.Errorf("failed deploy = %+v", d.Deploy)
	}
	// What a caller gets is a copy.
	d.Deploy.Missing[0] = "changed"
	if again, _ := s.Deployment(a.Hostname); again.Deploy.Missing[0] != "A" {
		t.Error("a caller could change the stored state")
	}

	second, _ := s.StartDeploy(a.Hostname, "fetch")
	s.SetDeployStep(a.Hostname, "build")
	s.SetDeployCommit(a.Hostname, "abc123")
	other, _ := s.StartDeploy(b.Hostname, "fetch")
	s.FinishDeploy(b.Hostname, api.DeploySucceeded, "", nil, "")
	if second != first+1 || other != second+1 {
		t.Errorf("deploy ids = %d, %d, %d; want them to count up", first, second, other)
	}

	// A restart of the worker fails whatever was still running, and nothing else.
	s, _ = Open(dir)
	if n, err := s.FailInterrupted(); n != 1 || err != nil {
		t.Errorf("FailInterrupted = %d, %v", n, err)
	}
	if d, _ = s.Deployment(a.Hostname); d.Deploy.Status != api.DeployFailed || d.Deploy.Error == "" || d.Deploy.Step != "build" || d.Deploy.Commit != "abc123" {
		t.Errorf("interrupted deploy = %+v", d.Deploy)
	}
	if d, _ = s.Deployment(b.Hostname); d.Deploy.Status != api.DeploySucceeded {
		t.Errorf("finished deploy was changed: %+v", d.Deploy)
	}
	if next, _ := s.StartDeploy(b.Hostname, "fetch"); next != other+1 {
		t.Errorf("deploy id after reopening = %d, want %d", next, other+1)
	}
}

func TestAuditAndDamage(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	s.Audit("cli", "deploy", "a.example.com", "ok", "")
	s.Audit("cli", "env", "a.example.com", "failed", "set TOKEN error: no")
	data, err := os.ReadFile(filepath.Join(dir, "audit.log"))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if err != nil || len(lines) != 2 {
		t.Fatalf("audit.log = %q, %v", data, err)
	}
	var entry map[string]string
	if err := json.Unmarshal([]byte(lines[1]), &entry); err != nil || entry["action"] != "env" || entry["result"] != "failed" || entry["at"] == "" {
		t.Errorf("audit line = %q, %v", lines[1], err)
	}
	if st, _ := os.Stat(filepath.Join(dir, "audit.log")); st.Mode().Perm() != 0o600 {
		t.Errorf("audit.log mode = %v; want 0600", st.Mode().Perm())
	}

	// A damaged state file stops the worker instead of starting empty and
	// handing out ports that are in use.
	os.WriteFile(filepath.Join(dir, "state.json"), []byte("{not json"), 0o600)
	if _, err := Open(dir); err == nil {
		t.Error("a damaged state file was accepted")
	}
}
