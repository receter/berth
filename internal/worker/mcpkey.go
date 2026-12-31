//go:build linux

package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/rootfile"
)

// keyOptions is what sshd applies to every key that may start the MCP
// server: no shell, no terminal, no forwarding, and one command whatever
// the client asks for.
const keyOptions = `restrict,command="` + config.Binary + ` mcp"`

// deployOptions starts the options of a remote-deploy key. The hostname of
// its deployment and a closing quote follow. Whatever the client asks for,
// sshd starts this one command, so the key can deploy that deployment from
// the branch it already has, and do nothing else.
const deployOptions = `restrict,command="` + config.Binary + ` remote-deploy run `

var (
	keyTypes = map[string]bool{
		"ssh-ed25519": true, "ssh-rsa": true,
		"ecdsa-sha2-nistp256": true, "ecdsa-sha2-nistp384": true, "ecdsa-sha2-nistp521": true,
		"sk-ssh-ed25519@openssh.com": true, "sk-ecdsa-sha2-nistp256@openssh.com": true,
	}
	keyCommentRE = regexp.MustCompile(`^[A-Za-z0-9@._+ -]{0,100}$`)
)

// sshKey is a key in one of the two lists. A remote-deploy key also names
// the one deployment it may deploy; host is empty for a key of an agent.
type sshKey struct{ typ, blob, comment, host string }

// parsePublicKey reads a key as it stands in an id_ed25519.pub file. It
// refuses anything else, in particular a line that brings its own options.
func parsePublicKey(line string) (sshKey, error) {
	bad := errors.New(`not an SSH public key: give the one line of a .pub file, such as "ssh-ed25519 AAAA... name"`)
	fields := strings.Fields(line)
	if len(fields) < 2 || strings.ContainsAny(line, "\r\n") || !keyTypes[fields[0]] {
		return sshKey{}, bad
	}
	k := sshKey{typ: fields[0], blob: fields[1], comment: strings.Join(fields[2:], " ")}
	raw, err := base64.StdEncoding.DecodeString(k.blob)
	if err != nil || len(raw) < 4+len(k.typ) || len(raw) > 8192 {
		return sshKey{}, bad
	}
	// The key data starts with its own type name.
	if n := binary.BigEndian.Uint32(raw); int(n) != len(k.typ) || string(raw[4:4+n]) != k.typ {
		return sshKey{}, bad
	}
	if !keyCommentRE.MatchString(k.comment) {
		return sshKey{}, errors.New("the name at the end of the key may only contain letters, digits, spaces and @ . _ + -")
	}
	return k, nil
}

func (k sshKey) line() string {
	options := keyOptions
	if k.host != "" {
		options = deployOptions + k.host + `"`
	}
	return strings.TrimSpace(options + " " + k.typ + " " + k.blob + " " + k.comment)
}

func (k sshKey) fingerprint() string {
	raw, _ := base64.StdEncoding.DecodeString(k.blob)
	sum := sha256.Sum256(raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// readKeys reads the keys from an authorized_keys file that Berth wrote:
// the list of remote-deploy keys, or the list of an agent's keys.
func readKeys(path string, remote bool) ([]sshKey, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []sshKey
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, ok := parseLine(line, remote)
		if !ok {
			return nil, fmt.Errorf("%s line %d was not written by Berth; fix or remove it by hand", path, i+1)
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// parseLine reads one line that Berth wrote to a key list. Any other
// options, or a deployment name that is not a hostname, make it foreign.
func parseLine(line string, remote bool) (sshKey, bool) {
	host := ""
	if remote {
		rest, ok := strings.CutPrefix(line, deployOptions)
		name, key, found := strings.Cut(rest, `" `)
		parsed, err := ids.ParseHostname(name)
		if !ok || !found || err != nil || parsed.String() != name {
			return sshKey{}, false
		}
		host, line = name, key
	} else {
		rest, ok := strings.CutPrefix(line, keyOptions+" ")
		if !ok {
			return sshKey{}, false
		}
		line = rest
	}
	k, err := parsePublicKey(line)
	k.host = host
	return k, err == nil
}

const (
	mcpKeysHeader    = "# Managed by Berth: SSH keys that may start the MCP server and nothing else.\n# Change this list with \"berth mcp-key\", not by hand.\n"
	deployKeysHeader = "# Managed by Berth: SSH keys that may each deploy one deployment and nothing else.\n# Change this list with \"berth remote-deploy\", not by hand.\n"
)

func writeKeys(path, header string, keys []sshKey) error {
	var b bytes.Buffer
	b.WriteString(header)
	for _, k := range keys {
		b.WriteString(k.line() + "\n")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return rootfile.Write(path, b.String())
}

// mcpKey lists the keys that may start the MCP server, after adding or
// removing one.
func (w *Worker) mcpKey(ctx context.Context, req api.McpKeyRequest) (api.McpKeyResponse, error) {
	w.admin.Lock()
	defer w.admin.Unlock()
	keys, err := changeKeys(w.keysPath, req)
	if err != nil {
		return api.McpKeyResponse{}, err
	}
	resp := api.McpKeyResponse{Keys: []api.McpKeyInfo{}}
	for _, k := range keys {
		resp.Keys = append(resp.Keys, api.McpKeyInfo{Type: k.typ, Fingerprint: k.fingerprint(), Comment: k.comment})
	}
	return resp, nil
}

func changeKeys(path string, req api.McpKeyRequest) ([]sshKey, error) {
	keys, err := readKeys(path, false)
	if err != nil {
		return nil, err
	}
	switch {
	case req.Add != "":
		k, err := parsePublicKey(req.Add)
		if err != nil {
			return nil, userError{err.Error()}
		}
		for _, have := range keys {
			if have.blob == k.blob {
				return keys, nil // already allowed
			}
		}
		keys = append(keys, k)
	case req.Remove != 0:
		if req.Remove < 1 || req.Remove > len(keys) {
			return nil, userErr("there is no key number %d; see \"berth mcp-key\"", req.Remove)
		}
		keys = append(keys[:req.Remove-1], keys[req.Remove:]...)
	default:
		return keys, nil
	}
	return keys, writeKeys(path, mcpKeysHeader, keys)
}
