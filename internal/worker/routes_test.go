//go:build linux

package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/state"
)

// server starts a worker with empty state and its own folders, and
// treats every request as coming from the command line. No request in
// this file gets as far as touching the system outside those folders.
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
		keysPath:       filepath.Join(t.TempDir(), ".ssh", "authorized_keys"),
		deployKeysPath: filepath.Join(t.TempDir(), ".ssh", "authorized_keys"),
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

// An agent may add deployments only for the GitHub owners that were allowed
// on the server's command line. Root may add any.
func TestAgentsNeedAnAllowedOwner(t *testing.T) {
	agent, w := serverFor(t, &caller{source: "mcp"})
	create := `{"repo": "you/shop", "hostname": "shop.example.com"}`
	if status, text := post(t, agent, api.Create, create); status != http.StatusBadRequest || !strings.Contains(text, "allowed_owners") {
		t.Errorf("an agent creating with no owner allowed got %d %q", status, text)
	}
	if err := w.store.SetAllowedOwners([]string{"My-Org", "You"}); err != nil {
		t.Fatal(err)
	}
	if status, text := post(t, agent, api.Create, `{"repo": "other/shop", "hostname": "shop.example.com"}`); status != http.StatusBadRequest ||
		!strings.Contains(text, `"other"`) || !strings.Contains(text, "My-Org, You") {
		t.Errorf("an agent creating for another owner got %d %q", status, text)
	}
	// GitHub ignores case in owner names. Past the gate, create fails for
	// lack of a server to work on.
	if _, text := post(t, agent, api.Create, create); strings.Contains(text, "allowed") {
		t.Errorf("an agent creating for an allowed owner was refused: %q", text)
	}
	// A bad request is still answered as one, whoever sends it.
	if status, text := post(t, agent, api.Create, `{"repo": "bad", "hostname": "a.example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "invalid repo") {
		t.Errorf("an agent creating with a bad repo got %d %q", status, text)
	}

	root, _ := server(t)
	if _, text := post(t, root, api.Create, create); strings.Contains(text, "allowed") {
		t.Errorf("root was held to the list of owners: %q", text)
	}
}

func TestAllowedOwnersSetting(t *testing.T) {
	srv, _ := server(t)
	if _, body := post(t, srv, api.Config, `{}`); !strings.Contains(body, `"allowed_owners":[]`) {
		t.Errorf("config at first: %s", body)
	}
	if status, body := post(t, srv, api.Config, `{"key": "allowed_owners", "value": "you, My-Org,,YOU"}`); status != http.StatusOK || !strings.Contains(body, `"allowed_owners":["you","My-Org"]`) {
		t.Fatalf("config set: %d %s", status, body)
	}
	for _, value := range []string{"you/shop", "-you", "you me", "https://github.com/you", strings.Repeat("a", 40)} {
		if status, body := post(t, srv, api.Config, `{"key": "allowed_owners", "value": "`+value+`"}`); status != http.StatusBadRequest {
			t.Errorf("allowed_owners = %q: %d %s", value, status, body)
		}
	}
	if _, body := post(t, srv, api.Config, `{}`); !strings.Contains(body, `"allowed_owners":["you","My-Org"]`) {
		t.Errorf("config after refused changes: %s", body)
	}
	if _, body := post(t, srv, api.Config, `{"key": "allowed_owners", "value": ""}`); !strings.Contains(body, `"allowed_owners":[]`) {
		t.Errorf("config after clearing: %s", body)
	}
}

// An agent may change only the names that the repo's .env.example lists.
// Other names can be instructions to the app or to Compose, such as
// NODE_OPTIONS. Root may set any name.
func TestAgentsSetOnlyNamesFromTheExample(t *testing.T) {
	agent, w := serverFor(t, &caller{source: "mcp"})
	dir := project(t)
	host, _ := ids.ParseHostname("shop.example.com")
	repo, _ := ids.ParseRepo("you/shop")
	branch, _ := ids.ParseBranch("main")
	if _, err := w.store.Create(host, repo, branch, dir, "ssh-ed25519 AAAA"); err != nil {
		t.Fatal(err)
	}

	// Before the first deploy there is no checkout, so no name is listed.
	if status, text := post(t, agent, api.Env, `{"hostname": "shop.example.com", "generate": ["SESSION_SECRET"]}`); status != http.StatusBadRequest || !strings.Contains(text, "deploy first") {
		t.Errorf("an agent setting a value before the first fetch got %d %q", status, text)
	}
	example := "# Secrets\nSESSION_SECRET=\nexport ADMIN_TOKEN=\nAPP_PORT=3000\n"
	if err := os.WriteFile(filepath.Join(dir, "repo", ".env.example"), []byte(example), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"hostname": "shop.example.com", "set": {"NODE_OPTIONS": "--import=x"}}`,
		`{"hostname": "shop.example.com", "set": {"SESSION_SECRET": "a-good-value", "COMPOSE_PROFILES": "debug"}}`,
		`{"hostname": "shop.example.com", "generate": ["LD_PRELOAD"]}`,
		`{"hostname": "shop.example.com", "unset": ["PATH"]}`,
	} {
		if status, text := post(t, agent, api.Env, body); status != http.StatusBadRequest || !strings.Contains(text, ".env.example") {
			t.Errorf("an agent sending %s got %d %q", body, status, text)
		}
	}
	if vars, err := readEnv(dir); err != nil || len(vars) != 0 {
		t.Errorf("a refused request changed .env: %v, %v", vars, err)
	}
	if status, text := post(t, agent, api.Env, `{"hostname": "shop.example.com", "set": {"APP_PORT": "1"}}`); status != http.StatusBadRequest || !strings.Contains(text, "set by Berth") {
		t.Errorf("an agent setting APP_PORT got %d %q", status, text)
	}
	if status, body := post(t, agent, api.Env, `{"hostname": "shop.example.com", "set": {"ADMIN_TOKEN": "a-good-value"}, "generate": ["SESSION_SECRET"]}`); status != http.StatusOK || !strings.Contains(body, `"set":["ADMIN_TOKEN","SESSION_SECRET"]`) || !strings.Contains(body, `"missing":[]`) {
		t.Errorf("an agent setting listed names got %d %s", status, body)
	}
	if status, body := post(t, agent, api.Env, `{"hostname": "shop.example.com", "unset": ["ADMIN_TOKEN"]}`); status != http.StatusOK || !strings.Contains(body, `"missing":["ADMIN_TOKEN"]`) {
		t.Errorf("an agent removing a listed name got %d %s", status, body)
	}

	// The command line is not held to the list.
	root := withCaller(context.Background(), caller{source: "cli", admin: true})
	if resp, err := w.env(root, api.EnvRequest{Hostname: "shop.example.com", Set: map[string]string{"NODE_OPTIONS": "--max-old-space-size=512"}}); err != nil || !slices.Contains(resp.Set, "NODE_OPTIONS") {
		t.Errorf("root setting an unlisted name: %v, %v", resp, err)
	}
}

// The URL of a new deployment must be free. Sending create again continues
// a deployment that was never deployed, but must not pass for one that is
// live: the next step would redeploy it.
func TestCreateRefusesAURLThatIsTaken(t *testing.T) {
	srv, w := server(t)
	host, _ := ids.ParseHostname("shop.example.com")
	repo, _ := ids.ParseRepo("you/shop")
	branch, _ := ids.ParseBranch("main")
	if _, err := w.store.Create(host, repo, branch, project(t), "ssh-ed25519 AAAA"); err != nil {
		t.Fatal(err)
	}
	if status, text := post(t, srv, api.Create, `{"repo": "other/shop", "hostname": "shop.example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "already the URL of a deployment of you/shop") {
		t.Errorf("create for another repo: %d %q", status, text)
	}
	// Not deployed yet: the same deployment comes back, and its branch can
	// still change.
	if status, body := post(t, srv, api.Create, `{"repo": "you/shop", "hostname": "shop.example.com", "branch": "dev"}`); status != http.StatusOK || !strings.Contains(body, `"branch":"dev"`) {
		t.Errorf("create again before the first deploy: %d %s", status, body)
	}
	if err := w.store.SetLiveCommit("shop.example.com", "abc123"); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"repo": "you/shop", "hostname": "shop.example.com"}`,
		`{"repo": "you/shop", "hostname": "shop.example.com", "branch": "dev"}`,
		`{"repo": "you/shop", "hostname": "shop.example.com", "branch": "main"}`,
	} {
		if status, text := post(t, srv, api.Create, body); status != http.StatusBadRequest || !strings.Contains(text, "already deployed") {
			t.Errorf("create %s for a live deployment: %d %q", body, status, text)
		}
	}
}

// A certificate that is already on the server belongs to a site that was
// set up by hand. Berth would use it, and delete it on removal.
func TestCreateRefusesAHostnameWithAForeignCertificate(t *testing.T) {
	srv, _ := server(t)
	old := hasCert
	hasCert = func(h ids.Hostname) bool { return h.String() == "old.example.com" }
	t.Cleanup(func() { hasCert = old })
	if status, text := post(t, srv, api.Create, `{"repo": "you/shop", "hostname": "old.example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "certbot delete --cert-name old.example.com") {
		t.Errorf("create at a hostname with a certificate: %d %q", status, text)
	}
	if _, text := post(t, srv, api.Create, `{"repo": "you/shop", "hostname": "new.example.com"}`); strings.Contains(text, "certificate") {
		t.Errorf("create at a free hostname: %q", text)
	}
}

func TestAccessProblem(t *testing.T) {
	cases := []struct {
		exit   int
		output string
		want   string
	}{
		{2, "", api.ProblemBranch},
		{128, "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository.\n", api.ProblemKey},
		{128, "ERROR: Repository not found.\nfatal: Could not read from remote repository.\n", api.ProblemKey},
		{128, "ssh: connect to host github.com port 22: Connection timed out\nfatal: Could not read from remote repository.\n", api.ProblemUnreachable},
		{128, "ssh: Could not resolve hostname github.com: Temporary failure in name resolution\n", api.ProblemUnreachable},
		{128, "Host key verification failed.\nfatal: Could not read from remote repository.\n", api.ProblemUnreachable},
		{-1, "", api.ProblemUnreachable},
	}
	for _, c := range cases {
		if got := accessProblem(c.exit, c.output); got != c.want {
			t.Errorf("accessProblem(%d, %q) = %q, want %q", c.exit, c.output, got, c.want)
		}
	}
	if got := lastLine("a\n\n  ssh: timed out  \n\n"); got != "ssh: timed out" {
		t.Errorf("lastLine = %q", got)
	}
}
