//go:build linux

package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
)

// A real Ed25519 public key, made for this test and used nowhere.
const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBJnVhiliU/dqWLG4pruw2ns7/c/SLFAyrSs5XbjHI/N"

func TestParsePublicKey(t *testing.T) {
	k, err := parsePublicKey(testKey + " me@laptop")
	if err != nil || k.typ != "ssh-ed25519" || k.comment != "me@laptop" || !strings.HasPrefix(k.fingerprint(), "SHA256:") {
		t.Fatalf("parsePublicKey = %+v, %v", k, err)
	}
	// What sshd gets: no shell, no forwarding, one command.
	want := `restrict,command="/usr/local/bin/berth mcp" ` + testKey + " me@laptop"
	if k.line() != want {
		t.Errorf("line = %q\nwant   %q", k.line(), want)
	}
	if k, err := parsePublicKey("  " + testKey + "  "); err != nil || k.comment != "" {
		t.Errorf("key without a name: %+v, %v", k, err)
	}
	bad := []string{
		"", "ssh-ed25519", "not a key",
		// Options of the caller's own would lift the restriction.
		`command="/bin/sh" ` + testKey,
		"no-pty " + testKey,
		testKey + "\nssh-ed25519 AAAA second",
		testKey + ` x" command="/bin/sh`,
		testKey + " name,with=odd;chars",
		"ssh-rsa " + strings.Fields(testKey)[1], // the type does not match the key
		"ssh-ed25519 AAAAnotbase64!!",
		"ssh-dss AAAAB3NzaC1kc3MAAACBAJ",
		"ssh-ed25519 " + strings.Repeat("A", 20000),
	}
	for _, s := range bad {
		if k, err := parsePublicKey(s); err == nil {
			t.Errorf("parsePublicKey(%q) = %+v; want an error", s, k)
		}
	}
}

func TestChangeKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ssh", "authorized_keys")
	if keys, err := changeKeys(path, api.McpKeyRequest{}); err != nil || len(keys) != 0 {
		t.Fatalf("empty list = %v, %v", keys, err)
	}
	if _, err := changeKeys(path, api.McpKeyRequest{Add: testKey + " laptop"}); err != nil {
		t.Fatal(err)
	}
	// The same key again changes nothing.
	keys, err := changeKeys(path, api.McpKeyRequest{Add: testKey + " same key other name"})
	if err != nil || len(keys) != 1 || keys[0].comment != "laptop" {
		t.Errorf("after adding twice: %+v, %v", keys, err)
	}
	data, _ := os.ReadFile(path)
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		lines++
		// Every line sshd reads carries the restriction.
		if !strings.HasPrefix(line, `restrict,command="/usr/local/bin/berth mcp" ssh-`) {
			t.Errorf("unrestricted line in authorized_keys: %q", line)
		}
	}
	if lines != 1 {
		t.Errorf("authorized_keys has %d key lines:\n%s", lines, data)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Errorf("authorized_keys mode = %v", st.Mode().Perm())
	}

	if _, err := changeKeys(path, api.McpKeyRequest{Add: `command="/bin/sh" ` + testKey}); err == nil {
		t.Error("a key with its own options was added")
	}
	if _, err := changeKeys(path, api.McpKeyRequest{Remove: 2}); err == nil {
		t.Error("a key that is not in the list was removed")
	}
	if keys, err := changeKeys(path, api.McpKeyRequest{Remove: 1}); err != nil || len(keys) != 0 {
		t.Errorf("after removing: %+v, %v", keys, err)
	}

	// A line someone added by hand is not silently kept or rewritten.
	os.WriteFile(path, []byte(testKey+" added by hand\n"), 0o644)
	if _, err := changeKeys(path, api.McpKeyRequest{}); err == nil {
		t.Error("an unrestricted line written by hand was accepted")
	}
}
