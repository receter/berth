//go:build linux

package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/state"
)

// server starts a worker with empty state and its own config file. Every
// request in this file is refused before the worker would touch the system.
func server(t *testing.T) (*httptest.Server, *Worker) {
	t.Helper()
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.toml")
	projects := filepath.Join(t.TempDir(), "projects")
	if err := os.WriteFile(configPath, []byte("projects_dir = \""+projects+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := &Worker{store: store, configPath: configPath, ctx: context.Background(), busy: map[string]bool{}}
	srv := httptest.NewServer(w.routes())
	t.Cleanup(srv.Close)
	return srv, w
}

func post(t *testing.T, srv *httptest.Server, action, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(srv.URL+"/v1/"+action, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		var raw json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	var e api.Error
	json.NewDecoder(resp.Body).Decode(&e)
	return resp.StatusCode, e.Error
}

func TestRequestsAreValidatedInTheWorker(t *testing.T) {
	srv, _ := server(t)
	cases := []struct {
		action, body, want string
	}{
		{api.Create, `{"repo": "git@github.com:o/r.git", "hostname": "a.example.com"}`, "invalid repo"},
		{api.Create, `{"repo": "o/r", "hostname": "*.example.com"}`, "invalid URL"},
		{api.Create, `{"repo": "o/r", "hostname": "my_app.example.com"}`, `use "my-app.example.com" instead`},
		{api.Create, `{"repo": "o/r", "hostname": "a.example.com", "branch": "--upload-pack=id"}`, "invalid branch"},
		{api.Create, `{"repo": "o/r", "hostname": "a.example.com", "extra": 1}`, "invalid request"},
		{api.Create, `not json`, "invalid request"},
		{api.Deploy, `{"hostname": "../etc"}`, "invalid URL"},
		{api.Deploy, `{"hostname": "a.example.com"}`, "no deployment at a.example.com"},
		{api.Access, `{"hostname": "a.example.com"}`, "no deployment at a.example.com"},
		{api.Status, `{"hostname": "a.example.com"}`, "no deployment at a.example.com"},
		{api.Logs, `{"hostname": "a.example.com"}`, "no deployment at a.example.com"},
		{api.Remove, `{"hostname": "a.example.com"}`, "no deployment at a.example.com"},
		{api.Env, `{"hostname": "a.example.com", "set": {"A": "1"}}`, "no deployment at a.example.com"},
		{api.Config, `{"key": "socket", "value": "/tmp/x"}`, "unknown setting"},
		{api.Config, `{"key": "default_domain", "value": "not a domain"}`, "default_domain must be a domain"},
	}
	for _, c := range cases {
		status, text := post(t, srv, c.action, c.body)
		if status != http.StatusBadRequest || !strings.Contains(text, c.want) {
			t.Errorf("%s %s: got %d %q, want 400 with %q", c.action, c.body, status, text, c.want)
		}
	}
	if status, body := post(t, srv, api.List, `{}`); status != http.StatusOK || !strings.Contains(body, `"deployments":[]`) {
		t.Errorf("list on an empty server: %d %s", status, body)
	}
}

func TestConfigIsReadOnEveryRequest(t *testing.T) {
	srv, w := server(t)
	if status, body := post(t, srv, api.Config, `{"key": "default_domain", "value": "spacequests.io"}`); status != http.StatusOK || !strings.Contains(body, `"default_domain":"spacequests.io"`) {
		t.Fatalf("config set: %d %s", status, body)
	}
	if _, body := post(t, srv, api.List, `{}`); !strings.Contains(body, `"default_domain":"spacequests.io"`) {
		t.Errorf("list does not show the new default domain: %s", body)
	}
	// An edit of the file by hand is picked up without a restart.
	if err := config.Set(w.configPath, "default_domain", "example.org"); err != nil {
		t.Fatal(err)
	}
	if _, body := post(t, srv, api.Config, `{}`); !strings.Contains(body, `"default_domain":"example.org"`) {
		t.Errorf("config after an edit by hand: %s", body)
	}
}

func TestOnlyKnownActionsExist(t *testing.T) {
	srv, _ := server(t)
	for _, action := range []string{"shell", "exec", "nginx", "domain", ""} {
		if status, _ := post(t, srv, action, `{}`); status != http.StatusNotFound {
			t.Errorf("action %q answered %d, want 404", action, status)
		}
	}
	resp, err := http.Get(srv.URL + "/v1/" + api.List)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET answered %d, want 405", resp.StatusCode)
	}
}

func TestLock(t *testing.T) {
	w := &Worker{busy: map[string]bool{}}
	if !w.lock("a.example.com") || w.lock("a.example.com") {
		t.Error("a deployment could be locked twice")
	}
	if !w.lock("b.example.com") {
		t.Error("one deployment's lock blocked another")
	}
	w.unlock("a.example.com")
	if !w.lock("a.example.com") {
		t.Error("the lock was not released")
	}
}
