//go:build linux

package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/state"
)

// post sends one action to a worker that has an empty database. Every
// request in this file is refused before the worker would touch the system.
func post(t *testing.T, action, body string) (int, string) {
	t.Helper()
	db, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w := &Worker{cfg: config.Config{ProjectsDir: t.TempDir()}, db: db, ctx: context.Background(), busy: map[string]bool{}}
	srv := httptest.NewServer(w.routes())
	t.Cleanup(srv.Close)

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
	cases := []struct {
		action, body, want string
	}{
		{api.Create, `{"name": "Bad Name", "repo": "git@github.com:o/r.git", "hostname": "a.example.com"}`, "invalid project name"},
		{api.Create, `{"name": "demo", "repo": "https://github.com/o/r.git", "hostname": "a.example.com"}`, "invalid repo"},
		{api.Create, `{"name": "demo", "repo": "git@github.com:o/r.git", "hostname": "*.example.com"}`, "invalid hostname"},
		{api.Create, `{"name": "demo", "repo": "git@github.com:o/r.git", "hostname": "a.example.com", "extra": 1}`, "invalid request"},
		{api.Create, `not json`, "invalid request"},
		{api.Create, `{"name": "demo", "repo": "git@github.com:o/r.git", "hostname": "a.example.com"}`, "is not a registered domain"},
		{api.Domain, `{"domain": "not a domain"}`, "invalid domain"},
		{api.Domain, `{"domain": "berth-test.invalid"}`, "does not lead to this server"},
		{api.Deploy, `{"name": "../etc"}`, "invalid project name"},
		{api.Deploy, `{"name": "demo"}`, `no project named "demo"`},
		{api.Status, `{"name": "demo"}`, `no project named "demo"`},
		{api.Logs, `{"name": "demo"}`, `no project named "demo"`},
		{api.Remove, `{"name": "demo"}`, `no project named "demo"`},
		{api.Env, `{"name": "demo", "set": {"A": "1"}}`, `no project named "demo"`},
	}
	for _, c := range cases {
		status, text := post(t, c.action, c.body)
		if status != http.StatusBadRequest || !strings.Contains(text, c.want) {
			t.Errorf("%s %s: got %d %q, want 400 with %q", c.action, c.body, status, text, c.want)
		}
	}
	if status, body := post(t, api.List, `{}`); status != http.StatusOK || !strings.Contains(body, `"projects"`) {
		t.Errorf("list on an empty server: %d %s", status, body)
	}
}

func TestOnlyKnownActionsExist(t *testing.T) {
	for _, action := range []string{"shell", "exec", "nginx", ""} {
		if status, _ := post(t, action, `{}`); status != http.StatusNotFound {
			t.Errorf("action %q answered %d, want 404", action, status)
		}
	}
	db, _ := state.Open(filepath.Join(t.TempDir(), "state.db"))
	defer db.Close()
	w := &Worker{db: db, ctx: context.Background(), busy: map[string]bool{}}
	srv := httptest.NewServer(w.routes())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/v1/" + api.List)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET answered %d, want 405", resp.StatusCode)
	}
}

func TestProjectLock(t *testing.T) {
	w := &Worker{busy: map[string]bool{}}
	if !w.lock("demo") || w.lock("demo") {
		t.Error("a project could be locked twice")
	}
	if !w.lock("other") {
		t.Error("one project's lock blocked another")
	}
	w.unlock("demo")
	if !w.lock("demo") {
		t.Error("the lock was not released")
	}
}
