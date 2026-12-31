package mcpserver

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/client"
)

// fakeWorker answers on a Unix socket the way the worker does, and records
// what it was asked.
func fakeWorker(t *testing.T) *[]string {
	t.Helper()
	var asked []string
	mux := http.NewServeMux()
	answer := func(action string, resp any) {
		mux.HandleFunc("POST /v1/"+action, func(rw http.ResponseWriter, r *http.Request) {
			var body json.RawMessage
			json.NewDecoder(r.Body).Decode(&body)
			asked = append(asked, action+" "+string(body))
			if strings.Contains(string(body), "missing.example.com") {
				rw.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(rw).Encode(api.Error{Error: "there is no deployment at missing.example.com"})
				return
			}
			// A deployment that a workflow deploys.
			if st, ok := resp.(api.StatusResponse); ok && strings.Contains(string(body), "auto.example.com") {
				st.Hostname, st.RemoteDeploy = "auto.example.com", true
				resp = st
			}
			json.NewEncoder(rw).Encode(resp)
		})
	}
	dep := api.Deployment{
		Hostname: "shop.example.com", Repo: "you/shop", Branch: "main", Port: 20000,
		PublicKey: "ssh-ed25519 AAAA berth-shop.example.com", KeysURL: "https://github.com/you/shop/settings/keys",
		LiveCommit: "abc123", Health: api.HealthUp, SiteLive: true,
		Deploy: &api.DeployInfo{ID: 7, Status: api.DeployFailed, Step: api.StepBuild, Error: "the build failed", Log: "npm ERR!"},
	}
	answer(api.List, api.ListResponse{Deployments: []api.Deployment{dep}, DefaultDomain: "example.com"})
	answer(api.Create, dep)
	answer(api.Deploy, api.DeployResponse{DeployID: 8})
	answer(api.Status, api.StatusResponse{Deployment: dep, EnvSet: []string{"TOKEN"}, EnvMissing: []string{"SESSION_SECRET"}})
	answer(api.Logs, api.LogsResponse{Lines: "app-1  | The secret is ********"})
	answer(api.Env, api.EnvResponse{Set: []string{"SESSION_SECRET", "TOKEN"}, Missing: []string{}})

	socket := filepath.Join(t.TempDir(), "berth.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	old := client.Socket
	client.Socket = socket
	t.Cleanup(func() {
		srv.Close()
		client.Socket = old
	})
	return &asked
}

// connect starts the MCP server and a client that talks to it in memory.
func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := New("test").Connect(ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return text.String(), res.IsError
}

func TestTools(t *testing.T) {
	asked := fakeWorker(t)
	s := connect(t)

	// The agent gets these tools and no way to remove or reconfigure.
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" || tool.InputSchema == nil {
			t.Errorf("tool %s lacks a description or schema", tool.Name)
		}
	}
	if got := strings.Join(names, " "); got != "create_deployment deploy get_guide list_deployments logs set_env status" {
		t.Errorf("tools = %q", got)
	}

	out, isErr := callTool(t, s, "list_deployments", nil)
	if isErr || !strings.Contains(out, `"url":"shop.example.com"`) || !strings.Contains(out, `"running_commit":"abc123"`) || !strings.Contains(out, `"default_domain":"example.com"`) {
		t.Errorf("list_deployments = %s", out)
	}

	out, isErr = callTool(t, s, "create_deployment", map[string]any{"repo": "you/shop", "url": "https://Shop.example.com/"})
	if isErr || !strings.Contains(out, "gh repo deploy-key add - --repo you/shop") || !strings.Contains(out, `"public_key":"ssh-ed25519 AAAA berth-shop.example.com"`) {
		t.Errorf("create_deployment = %s", out)
	}

	out, isErr = callTool(t, s, "deploy", map[string]any{"url": "shop.example.com"})
	if isErr || !strings.Contains(out, `"deploy_id":8`) || !strings.Contains(out, `"started":true`) {
		t.Errorf("deploy = %s", out)
	}

	// A deployment that a workflow deploys is left to the workflow: the
	// agent is told so, and nothing is deployed until the user asks for a
	// deploy by hand.
	out, isErr = callTool(t, s, "status", map[string]any{"url": "auto.example.com"})
	if isErr || !strings.Contains(out, `"deployed_by_workflow":true`) {
		t.Errorf("status of a deployment with a workflow = %s", out)
	}
	out, isErr = callTool(t, s, "deploy", map[string]any{"url": "auto.example.com"})
	if isErr || !strings.Contains(out, `"started":false`) || strings.Contains(out, "deploy_id") ||
		!strings.Contains(out, "workflow") || !strings.Contains(out, `pushing to the branch \"main\" of you/shop`) || !strings.Contains(out, "by_hand") {
		t.Errorf("deploy of a deployment with a workflow = %s", out)
	}
	if strings.Contains(strings.Join(*asked, "\n"), `deploy {"hostname":"auto.example.com"}`) {
		t.Errorf("a deployment with a workflow was deployed without by_hand:\n%s", strings.Join(*asked, "\n"))
	}
	out, isErr = callTool(t, s, "deploy", map[string]any{"url": "auto.example.com", "by_hand": true})
	if isErr || !strings.Contains(out, `"deploy_id":8`) || !strings.Contains(out, `"started":true`) {
		t.Errorf("deploy by hand = %s", out)
	}

	out, isErr = callTool(t, s, "status", map[string]any{"url": "shop.example.com"})
	if isErr || !strings.Contains(out, `"env_missing":["SESSION_SECRET"]`) || !strings.Contains(out, `"status":"failed"`) || !strings.Contains(out, "npm ERR!") {
		t.Errorf("status = %s", out)
	}

	out, isErr = callTool(t, s, "logs", map[string]any{"url": "shop.example.com"})
	if isErr || !strings.Contains(out, "The secret is ********") {
		t.Errorf("logs = %s", out)
	}

	out, isErr = callTool(t, s, "set_env", map[string]any{"url": "shop.example.com", "set": map[string]any{"TOKEN": "s3cret-value-123"}, "generate": []any{"SESSION_SECRET"}})
	if isErr || strings.Contains(out, "s3cret-value-123") || !strings.Contains(out, `"set":["SESSION_SECRET","TOKEN"]`) {
		t.Errorf("set_env = %s; the value must not come back", out)
	}

	// Guides come from the program itself, without asking the worker.
	out, isErr = callTool(t, s, "get_guide", nil)
	if isErr || !strings.Contains(out, `"stacks":["node-sqlite"]`) || !strings.Contains(out, "Repo rules") || strings.Contains(out, `"files"`) {
		t.Errorf("get_guide = %s", out)
	}
	out, isErr = callTool(t, s, "get_guide", map[string]any{"stack": "node-sqlite"})
	if isErr || !strings.Contains(out, `"path":".dockerignore"`) || !strings.Contains(out, `"path":"Dockerfile"`) || !strings.Contains(out, "# berth: node-sqlite v1") {
		t.Errorf("get_guide node-sqlite = %s", out)
	}
	if out, isErr = callTool(t, s, "get_guide", map[string]any{"stack": "../general.md"}); !isErr || !strings.Contains(out, "node-sqlite") {
		t.Errorf("get_guide for an unknown stack = %q, isError %v", out, isErr)
	}

	// A worker error becomes a tool error the agent can read.
	out, isErr = callTool(t, s, "status", map[string]any{"url": "missing.example.com"})
	if !isErr || !strings.Contains(out, "no deployment at missing.example.com") {
		t.Errorf("status of an unknown deployment = %q, isError %v", out, isErr)
	}
	// A URL is required; the agent cannot leave the choice to the server.
	if res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "deploy", Arguments: map[string]any{}}); err == nil && !res.IsError {
		t.Error("deploy without a url was accepted")
	}

	all := strings.Join(*asked, "\n")
	for _, want := range []string{
		`create {"repo":"you/shop","hostname":"shop.example.com","branch":""}`,
		`deploy {"hostname":"shop.example.com"}`,
		`deploy {"hostname":"auto.example.com"}`,
		`env {"hostname":"shop.example.com","set":{"TOKEN":"s3cret-value-123"},"generate":["SESSION_SECRET"]}`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the worker was not asked %s; it got:\n%s", want, all)
		}
	}
	if strings.Contains(all, "remove") || strings.Contains(all, "config") || strings.Contains(all, "guide") {
		t.Errorf("the MCP server asked for something it has no tool for:\n%s", all)
	}
}
