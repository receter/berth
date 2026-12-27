package state

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func open(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func TestProjects(t *testing.T) {
	db, path := open(t)
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("state.db mode = %v, %v; want 0600", st.Mode().Perm(), err)
	}

	port, err := db.FreePort()
	if err != nil || port != PortMin {
		t.Fatalf("FreePort = %d, %v", port, err)
	}
	a := Project{Name: "alpha", Repo: "git@github.com:o/alpha.git", Hostname: "alpha.example.com", Port: port, Dir: "/srv/berth/alpha", PublicKey: "ssh-ed25519 AAAA"}
	if err := db.CreateProject(a); err != nil {
		t.Fatal(err)
	}
	if port, _ = db.FreePort(); port != PortMin+1 {
		t.Errorf("second FreePort = %d", port)
	}
	// The name, hostname and port are each unique.
	for _, dup := range []Project{
		{Name: "alpha", Hostname: "other.example.com", Port: 20500},
		{Name: "beta", Hostname: "alpha.example.com", Port: 20500},
		{Name: "beta", Hostname: "beta.example.com", Port: PortMin},
	} {
		if err := db.CreateProject(dup); err == nil {
			t.Errorf("CreateProject(%+v) succeeded; want a conflict", dup)
		}
	}

	got, err := db.Project("alpha")
	if err != nil || got.Repo != a.Repo || got.Port != PortMin || got.Dir != a.Dir || got.CreatedAt == "" {
		t.Errorf("Project = %+v, %v", got, err)
	}
	if _, err := db.Project("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: %v", err)
	}
	if owner, _ := db.HostnameOwner("alpha.example.com"); owner != "alpha" {
		t.Errorf("HostnameOwner = %q", owner)
	}
	if owner, err := db.HostnameOwner("free.example.com"); owner != "" || err != nil {
		t.Errorf("HostnameOwner(free) = %q, %v", owner, err)
	}

	if err := db.SetLiveCommit("alpha", "abc123"); err != nil {
		t.Fatal(err)
	}
	list, err := db.Projects()
	if err != nil || len(list) != 1 || list[0].LiveCommit != "abc123" {
		t.Errorf("Projects = %+v, %v", list, err)
	}

	// Removing a project frees its port and drops its deploys.
	if _, err := db.StartDeploy("alpha", "fetch"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteProject("alpha"); err != nil {
		t.Fatal(err)
	}
	if port, _ = db.FreePort(); port != PortMin {
		t.Errorf("FreePort after delete = %d", port)
	}
	if _, err := db.LastDeploy("alpha"); !errors.Is(err, ErrNotFound) {
		t.Errorf("deploys survived the delete: %v", err)
	}
}

func TestDeploys(t *testing.T) {
	db, path := open(t)
	if _, err := db.LastDeploy("alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LastDeploy on empty db: %v", err)
	}
	first, _ := db.StartDeploy("alpha", "fetch")
	if err := db.FinishDeploy(first, Failed, "missing .env values", []string{"A", "B"}, "log"); err != nil {
		t.Fatal(err)
	}
	d, err := db.LastDeploy("alpha")
	if err != nil || d.Status != Failed || !reflect.DeepEqual(d.Missing, []string{"A", "B"}) || d.Log != "log" || d.FinishedAt == "" {
		t.Errorf("LastDeploy = %+v, %v", d, err)
	}

	second, _ := db.StartDeploy("alpha", "fetch")
	db.SetDeployStep(second, "build")
	db.SetDeployCommit(second, "abc123")
	other, _ := db.StartDeploy("beta", "fetch")
	db.FinishDeploy(other, Succeeded, "", nil, "")

	d, _ = db.LastDeploy("alpha")
	if d.ID != second || d.Status != Running || d.Step != "build" || d.Commit != "abc123" || len(d.Missing) != 0 {
		t.Errorf("running deploy = %+v", d)
	}

	// A restart of the worker fails whatever was still running, and nothing else.
	db.Close()
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := db.FailInterrupted(); n != 1 || err != nil {
		t.Errorf("FailInterrupted = %d, %v", n, err)
	}
	if d, _ = db.LastDeploy("alpha"); d.Status != Failed || d.Error == "" || d.Step != "build" {
		t.Errorf("interrupted deploy = %+v", d)
	}
	if d, _ = db.LastDeploy("beta"); d.Status != Succeeded {
		t.Errorf("finished deploy was changed: %+v", d)
	}
	if err := db.Audit("cli", "deploy", "alpha", "ok", ""); err != nil {
		t.Errorf("Audit: %v", err)
	}
}

func TestDomains(t *testing.T) {
	db, _ := open(t)
	if got, err := db.Domains(); err != nil || len(got) != 0 {
		t.Fatalf("Domains on an empty db = %q, %v", got, err)
	}
	for _, d := range []string{"spacequests.io", "example.com", "spacequests.io"} {
		if err := db.AddDomain(d); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := db.Domains(); !reflect.DeepEqual(got, []string{"example.com", "spacequests.io"}) {
		t.Errorf("Domains = %q", got)
	}
}
