package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
)

func TestTargets(t *testing.T) {
	for in, want := range map[string]string{
		"isdf.spacequests.io":          "isdf.spacequests.io",
		"https://isdf.spacequests.io/": "isdf.spacequests.io",
		"http://isdf.spacequests.io":   "isdf.spacequests.io",
		"  isdf.spacequests.io\n":      "isdf.spacequests.io",
		"https://ISDF.SpaceQuests.io/": "isdf.spacequests.io",
	} {
		if got := ids.URLHost(in); got != want {
			t.Errorf("URLHost(%q) = %q", in, got)
		}
		if isRepo(in) {
			t.Errorf("%q was taken for a repo", in)
		}
	}
	if !isRepo("receter/isdf") {
		t.Error("receter/isdf was not taken for a repo")
	}
}

func TestSuggestURL(t *testing.T) {
	list := api.ListResponse{
		DefaultDomain: "spacequests.io",
		Deployments:   []api.Deployment{{Hostname: "taken.spacequests.io"}},
	}
	for repo, want := range map[string]string{
		"receter/isdf":       "isdf.spacequests.io",
		"receter/My_App.web": "my-app-web.spacequests.io",
		"receter/taken":      "", // in use
		"receter/.github":    "github.spacequests.io",
		"no-slash":           "",
	} {
		if got := suggestURL(repo, list); got != want {
			t.Errorf("suggestURL(%q) = %q, want %q", repo, got, want)
		}
	}
	if got := suggestURL("receter/isdf", api.ListResponse{}); got != "" {
		t.Errorf("a URL was suggested without a default domain: %q", got)
	}
}

func TestAgoAndLastDeployed(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	for offset, want := range map[time.Duration]string{
		10 * time.Second: "just now",
		time.Minute:      "1 minute ago",
		59 * time.Minute: "59 minutes ago",
		time.Hour:        "1 hour ago",
		47 * time.Hour:   "1 day ago",
		49 * time.Hour:   "2 days ago",
	} {
		if got := ago(now.Add(-offset).Format(time.RFC3339), now); got != want {
			t.Errorf("ago(%v) = %q, want %q", offset, got, want)
		}
	}
	if got := ago("nonsense", now); got != "at an unknown time" {
		t.Errorf("ago(nonsense) = %q", got)
	}
	if got := lastDeployed(api.Deployment{}); got != "not deployed yet" {
		t.Errorf("lastDeployed of a new deployment = %q", got)
	}
	running := api.Deployment{LiveCommit: "abc", Deploy: &api.DeployInfo{Status: api.DeployRunning}}
	if got := lastDeployed(running); got != "deploying now" {
		t.Errorf("lastDeployed while deploying = %q", got)
	}
}

func TestFindAndOfRepo(t *testing.T) {
	all := []api.Deployment{
		{Hostname: "a.example.com", Repo: "o/app"},
		{Hostname: "b.example.com", Repo: "o/other"},
		{Hostname: "c.example.com", Repo: "O/App"},
	}
	if got := ofRepo(all, "o/app"); len(got) != 2 {
		t.Errorf("ofRepo = %v; GitHub repo names ignore case", hostnames(got))
	}
	if find(all, "b.example.com") == nil || find(all, "x.example.com") != nil {
		t.Error("find is wrong")
	}
}

// A workflow is given the server's host key, so that it accepts this
// server and no other. Only the type and the key go into the file.
func TestHostKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ssh_host_ed25519_key.pub")
	os.WriteFile(path, []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBJnVhiliU root@server\n"), 0o644)
	if got := hostKey(path); got != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBJnVhiliU" {
		t.Errorf("hostKey = %q", got)
	}
	// Without the key, the workflow says where to get it, and is not valid
	// until someone has.
	os.WriteFile(path, []byte("ssh-rsa AAAAB3NzaC1yc2E root@server\n"), 0o644)
	for _, p := range []string{path, filepath.Join(dir, "missing")} {
		if got := hostKey(p); !strings.HasPrefix(got, "<") || !strings.Contains(got, "ssh-keygen -F") {
			t.Errorf("hostKey(%s) = %q", p, got)
		}
	}
}

func TestListShowsRedirects(t *testing.T) {
	var out strings.Builder
	err := printList(&out, []api.Deployment{
		{Hostname: "shop.example.com", Repo: "you/shop", Branch: "main", Health: api.HealthNotDeployed},
		{Hostname: "www.example.com", Repo: "you/site", Branch: "main", LiveCommit: "0123456789abcdef", Health: api.HealthUp,
			Redirects: []string{"example.com", "old.example.org"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + out.String())
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("%d lines, want 5:\n%s", len(lines), out.String())
	}
	for i, want := range map[int]string{3: "redirects to www.example.com", 4: "redirects to www.example.com"} {
		if !strings.HasPrefix(lines[i], "https://") || !strings.HasSuffix(lines[i], want) {
			t.Errorf("line %d = %q", i+1, lines[i])
		}
	}
	// A redirect's text must not push the other columns apart.
	if !strings.Contains(lines[1], "you/shop  main") {
		t.Errorf("the columns were widened: %q", lines[1])
	}
}
