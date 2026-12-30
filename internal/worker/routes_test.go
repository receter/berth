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
	"github.com/receter/berth/internal/state"
)

// server starts a worker with empty state and its own folders, and
// treats every request as coming from the command line. Every request in
// this file is refused before the worker would touch the system.
func server(t *testing.T) (*httptest.Server, *Worker) {
	t.Helper()
	return serverFor(t, &caller{source: "cli", admin: true})
}

// serverFor does the same for a given caller, or for an unknown one.
func serverFor(t *testing.T, who *caller) (*httptest.Server, *Worker) {
	t.Helper()
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &Worker{
		store: store, projectsDir: filepath.Join(t.TempDir(), "projects"), ctx: context.Background(), busy: map[string]bool{},
		keysPath: filepath.Join(t.TempDir(), ".ssh", "authorized_keys"),
	}
	routes := w.routes()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if who != nil {
			r = r.WithContext(withCaller(r.Context(), *who))
		}
		routes.ServeHTTP(rw, r)
	}))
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

func TestDefaultDomain(t *testing.T) {
	srv, _ := server(t)
	if status, body := post(t, srv, api.Config, `{"key": "default_domain", "value": "spacequests.io"}`); status != http.StatusOK || !strings.Contains(body, `"default_domain":"spacequests.io"`) {
		t.Fatalf("config set: %d %s", status, body)
	}
	if _, body := post(t, srv, api.List, `{}`); !strings.Contains(body, `"default_domain":"spacequests.io"`) {
		t.Errorf("list does not show the new default domain: %s", body)
	}
	// Refused values and settings change nothing.
	for _, req := range []string{
		`{"key": "default_domain", "value": "Space Quests"}`,
		`{"key": "default_domain", "value": "https://spacequests.io"}`,
		`{"key": "projects_dir", "value": "/tmp/x"}`,
	} {
		if status, body := post(t, srv, api.Config, req); status != http.StatusBadRequest {
			t.Errorf("config %s: %d %s", req, status, body)
		}
	}
	if _, body := post(t, srv, api.Config, `{}`); !strings.Contains(body, `"default_domain":"spacequests.io"`) {
		t.Errorf("config after refused changes: %s", body)
	}
	if _, body := post(t, srv, api.Config, `{"key": "default_domain", "value": ""}`); !strings.Contains(body, `"default_domain":""`) {
		t.Errorf("config after clearing: %s", body)
	}
}

// The MCP server gets the actions an agent may use and no others. Someone
// who is neither root nor berth-mcp gets nothing.
func TestWhatEachCallerMayDo(t *testing.T) {
	agent, _ := serverFor(t, &caller{source: "mcp"})
	for _, action := range []string{api.Remove, api.Config, api.McpKey, api.Access} {
		status, text := post(t, agent, action, `{"hostname": "a.example.com"}`)
		if status != http.StatusForbidden || !strings.Contains(text, "only available on the server's command line") {
			t.Errorf("an agent calling %s got %d %q; want 403", action, status, text)
		}
	}
	// Allowed actions get past the gate and fail later, for lack of a deployment.
	for _, action := range []string{api.Deploy, api.Status, api.Logs} {
		if status, text := post(t, agent, action, `{"hostname": "a.example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "no deployment") {
			t.Errorf("an agent calling %s got %d %q", action, status, text)
		}
	}
	if status, _ := post(t, agent, api.List, `{}`); status != http.StatusOK {
		t.Errorf("an agent calling list got %d", status)
	}
	if status, text := post(t, agent, api.Create, `{"repo": "bad", "hostname": "a.example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "invalid repo") {
		t.Errorf("an agent calling create got %d %q", status, text)
	}

	stranger, _ := serverFor(t, nil)
	for _, action := range []string{api.List, api.Status, api.Deploy, api.Remove, api.McpKey} {
		if status, _ := post(t, stranger, action, `{}`); status != http.StatusForbidden {
			t.Errorf("an unknown caller calling %s got %d; want 403", action, status)
		}
	}
}

func TestMcpKeysOverTheSocket(t *testing.T) {
	srv, w := server(t)
	if status, body := post(t, srv, api.McpKey, `{"add": "`+testKey+` laptop"}`); status != http.StatusOK || !strings.Contains(body, `"comment":"laptop"`) || !strings.Contains(body, "SHA256:") {
		t.Fatalf("add: %d %s", status, body)
	}
	data, _ := os.ReadFile(w.keysPath)
	if !strings.Contains(string(data), `restrict,command="/usr/local/bin/berth mcp" `+testKey) {
		t.Errorf("authorized_keys:\n%s", data)
	}
	if status, text := post(t, srv, api.McpKey, `{"add": "command=\"/bin/sh\" `+testKey+`"}`); status != http.StatusBadRequest {
		t.Errorf("a key with options: %d %s", status, text)
	}
	if status, body := post(t, srv, api.McpKey, `{"remove": 1}`); status != http.StatusOK || !strings.Contains(body, `"keys":[]`) {
		t.Errorf("remove: %d %s", status, body)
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
