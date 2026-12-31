//go:build linux

package worker

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
)

// A second real Ed25519 public key, made for these tests and used nowhere.
const testKey2 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDlXhmovtwH8/NDx5SQM0FvgfS1CD7zBKVju245t0t3m"

func TestRemoteDeployKeyLine(t *testing.T) {
	k, err := parsePublicKey(testKey + " shop workflow")
	if err != nil {
		t.Fatal(err)
	}
	k.host = "shop.example.com"
	// What sshd gets: no shell, no forwarding, and one command that names
	// the deployment, whatever the client asks for.
	want := `restrict,command="/usr/local/bin/berth remote-deploy run shop.example.com" ` + testKey + " shop workflow"
	if k.line() != want {
		t.Fatalf("line = %q\nwant   %q", k.line(), want)
	}
	if back, ok := parseLine(want, true); !ok || back != k {
		t.Errorf("parseLine(%q) = %+v, %v", want, back, ok)
	}

	const options = `restrict,command="/usr/local/bin/berth remote-deploy run `
	foreign := []string{
		testKey,
		// A line of the other list.
		`restrict,command="/usr/local/bin/berth mcp" ` + testKey,
		// Anything but a plain hostname could change the command.
		options + `" ` + testKey,
		options + `Shop.Example.com" ` + testKey,
		options + `shop.example.com other.example.com" ` + testKey,
		options + `shop.example.com; sh" ` + testKey,
		options + `shop.example.com --help" ` + testKey,
		options + `shop.example.com",command="/bin/sh" ` + testKey,
		options + `shop.example.com" command="/bin/sh" ` + testKey,
		options + `shop.example.com" no-pty ` + testKey,
		options + `shop.example.com"` + testKey,
		`command="/usr/local/bin/berth remote-deploy run shop.example.com" ` + testKey,
	}
	for _, line := range foreign {
		if k, ok := parseLine(line, true); ok {
			t.Errorf("parseLine(%q) = %+v; want it refused", line, k)
		}
	}
	// A remote-deploy line is foreign to the list of an agent's keys.
	if k, ok := parseLine(want, false); ok {
		t.Errorf("the list of agent keys accepted %+v", k)
	}
}

func TestChangeDeployKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ssh", "authorized_keys")
	add := func(host, key string) ([]sshKey, error) {
		return changeDeployKeys(path, host, api.RemoteDeployRequest{Hostname: host, Add: key})
	}
	if keys, err := changeDeployKeys(path, "", api.RemoteDeployRequest{}); err != nil || len(keys) != 0 {
		t.Fatalf("empty list = %v, %v", keys, err)
	}
	if _, err := add("shop.example.com", testKey+" shop"); err != nil {
		t.Fatal(err)
	}
	// The same key for the same deployment changes nothing.
	if keys, err := add("shop.example.com", testKey+" other name"); err != nil || len(keys) != 1 || keys[0].comment != "shop" {
		t.Errorf("after adding twice: %+v, %v", keys, err)
	}
	// sshd uses the first line that matches a key, so a second deployment
	// for the same key would never be reached.
	if _, err := add("blog.example.com", testKey); err == nil || !strings.Contains(err.Error(), "already deploys shop.example.com") {
		t.Errorf("one key for two deployments: %v", err)
	}
	if _, err := add("blog.example.com", `command="/bin/sh" `+testKey2); err == nil {
		t.Error("a key with its own options was added")
	}
	keys, err := add("blog.example.com", testKey2+" blog")
	if err != nil || len(keys) != 2 || keys[1].host != "blog.example.com" {
		t.Fatalf("second key: %+v, %v", keys, err)
	}

	data, _ := os.ReadFile(path)
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		lines++
		// Every line sshd reads carries the restriction.
		if !strings.HasPrefix(line, `restrict,command="/usr/local/bin/berth remote-deploy run `) {
			t.Errorf("unrestricted line in authorized_keys: %q", line)
		}
	}
	if lines != 2 {
		t.Errorf("authorized_keys has %d key lines:\n%s", lines, data)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Errorf("authorized_keys mode = %v", st.Mode().Perm())
	}

	if _, err := changeDeployKeys(path, "", api.RemoteDeployRequest{Remove: 3}); err == nil {
		t.Error("a key that is not in the list was removed")
	}
	// Removing a deployment takes its keys along and leaves the others.
	if err := dropDeployKeys(path, "shop.example.com"); err != nil {
		t.Fatal(err)
	}
	if keys, _ := readKeys(path, true); len(keys) != 1 || keys[0].host != "blog.example.com" {
		t.Errorf("after dropping the keys of shop.example.com: %+v", keys)
	}
	if err := dropDeployKeys(path, "nothing.example.com"); err != nil {
		t.Error(err)
	}
	if keys, err := changeDeployKeys(path, "", api.RemoteDeployRequest{Remove: 1}); err != nil || len(keys) != 0 {
		t.Errorf("after removing: %+v, %v", keys, err)
	}
	// Without a list there is nothing to drop.
	if err := dropDeployKeys(filepath.Join(t.TempDir(), "missing"), "shop.example.com"); err != nil {
		t.Error(err)
	}

	// A line someone added by hand is not silently kept or rewritten.
	os.WriteFile(path, []byte(testKey+" added by hand\n"), 0o644)
	if _, err := changeDeployKeys(path, "", api.RemoteDeployRequest{}); err == nil {
		t.Error("an unrestricted line written by hand was accepted")
	}
}

func TestRemoteDeployKeysOverTheSocket(t *testing.T) {
	srv, w := server(t)
	// A key is only added for a deployment that exists.
	body := `{"hostname": "shop.example.com", "add": "` + testKey + ` shop workflow"}`
	if status, text := post(t, srv, api.RemoteDeploy, body); status != http.StatusBadRequest || !strings.Contains(text, "no deployment at shop.example.com") {
		t.Errorf("a key for a deployment that does not exist: %d %q", status, text)
	}
	if status, text := post(t, srv, api.RemoteDeploy, `{"hostname": "shop.example.com; sh", "add": "`+testKey+`"}`); status != http.StatusBadRequest {
		t.Errorf("a key for an invalid hostname: %d %q", status, text)
	}
	host, _ := ids.ParseHostname("shop.example.com")
	repo, _ := ids.ParseRepo("you/shop")
	branch, _ := ids.ParseBranch("main")
	if _, err := w.store.Create(host, repo, branch, project(t), "ssh-ed25519 AAAA"); err != nil {
		t.Fatal(err)
	}
	if status, text := post(t, srv, api.RemoteDeploy, body); status != http.StatusOK ||
		!strings.Contains(text, `"hostname":"shop.example.com"`) || !strings.Contains(text, `"comment":"shop workflow"`) || !strings.Contains(text, "SHA256:") {
		t.Fatalf("add: %d %s", status, text)
	}
	// Callers are told, so that an agent leaves the deploys to the workflow.
	if _, text := post(t, srv, api.Status, `{"hostname": "shop.example.com"}`); !strings.Contains(text, `"remote_deploy":true`) {
		t.Errorf("status with a remote-deploy key: %s", text)
	}
	data, _ := os.ReadFile(w.deployKeysPath)
	if !strings.Contains(string(data), `restrict,command="/usr/local/bin/berth remote-deploy run shop.example.com" `+testKey) {
		t.Errorf("authorized_keys:\n%s", data)
	}
	// The list of an agent's keys is a different file and stays empty.
	if data, _ := os.ReadFile(w.keysPath); len(data) != 0 {
		t.Errorf("the list of agent keys changed:\n%s", data)
	}
	if status, text := post(t, srv, api.RemoteDeploy, `{"remove": 1}`); status != http.StatusOK || !strings.Contains(text, `"keys":[]`) {
		t.Errorf("remove: %d %s", status, text)
	}
	if _, text := post(t, srv, api.Status, `{"hostname": "shop.example.com"}`); strings.Contains(text, "remote_deploy") {
		t.Errorf("status without a remote-deploy key: %s", text)
	}
}

// A remote-deploy key starts a deploy and follows it. It gets no other
// action, in particular none that reads logs, lists deployments or changes
// anything.
func TestWhatARemoteDeployKeyMayDo(t *testing.T) {
	remote, _ := serverFor(t, &caller{source: "remote-deploy", deployOnly: true})
	for _, action := range []string{api.Create, api.Env, api.Logs, api.List, api.Access, api.Remove, api.Config, api.McpKey, api.RemoteDeploy} {
		status, text := post(t, remote, action, `{"hostname": "a.example.com"}`)
		if status != http.StatusForbidden || !strings.Contains(text, "can only deploy") {
			t.Errorf("a remote-deploy key calling %s got %d %q; want 403", action, status, text)
		}
	}
	// Allowed actions get past the gate and fail later, for lack of a deployment.
	for _, action := range []string{api.Deploy, api.Status} {
		if status, text := post(t, remote, action, `{"hostname": "a.example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "no deployment") {
			t.Errorf("a remote-deploy key calling %s got %d %q", action, status, text)
		}
	}
	// An agent may not hand out remote-deploy keys.
	agent, _ := serverFor(t, &caller{source: "mcp"})
	if status, text := post(t, agent, api.RemoteDeploy, `{}`); status != http.StatusForbidden || !strings.Contains(text, "only available on the server's command line") {
		t.Errorf("an agent calling %s got %d %q; want 403", api.RemoteDeploy, status, text)
	}
}
