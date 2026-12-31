//go:build linux

package worker

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/ids"
)

func hosts(t *testing.T, names ...string) []ids.Hostname {
	t.Helper()
	var out []ids.Hostname
	for _, n := range names {
		h, err := ids.ParseHostname(n)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h)
	}
	return out
}

func TestPlanSite(t *testing.T) {
	own := hosts(t, "www.example.com")[0]
	cases := []struct {
		name      string
		covered   []string
		redirects []string
		live      []string
		pending   []string
		request   bool
	}{
		{"no certificate", nil, nil, nil, nil, true},
		{"no certificate, with a redirect", nil, []string{"example.com"}, nil, []string{"example.com"}, true},
		{"nothing to do", []string{"www.example.com"}, nil, nil, nil, false},
		{"nothing to do, with a redirect", []string{"example.com", "www.example.com"}, []string{"example.com"}, []string{"example.com"}, nil, false},
		{"a redirect was added", []string{"www.example.com"}, []string{"example.com"}, nil, []string{"example.com"}, true},
		{"a second redirect was added", []string{"www.example.com", "example.com"}, []string{"example.com", "old.example.org"},
			[]string{"example.com"}, []string{"old.example.org"}, true},
		// The certificate must lose the name, or its renewal fails once the
		// hostname points elsewhere.
		{"a redirect was removed", []string{"www.example.com", "example.com"}, nil, nil, nil, true},
		{"one was swapped for another", []string{"www.example.com", "example.com"}, []string{"old.example.org"}, nil, []string{"old.example.org"}, true},
		{"a certificate for other names", []string{"example.com"}, []string{"example.com"}, []string{"example.com"}, nil, true},
	}
	for _, c := range cases {
		live, pending, request := planSite(c.covered, own, hosts(t, c.redirects...))
		if !slices.Equal(live, hosts(t, c.live...)) || !slices.Equal(pending, hosts(t, c.pending...)) || request != c.request {
			t.Errorf("%s: live %v, pending %v, request %v", c.name, live, pending, request)
		}
	}
}

func TestNamesInCert(t *testing.T) {
	if names, err := namesInCert(filepath.Join(t.TempDir(), "none.pem")); err != nil || names != nil {
		t.Errorf("no file: %v, %v", names, err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var chain []byte
	// The site's certificate first, then the one that signed it, as in
	// Certbot's fullchain.pem.
	for i, names := range [][]string{{"www.example.com", "example.com"}, {"ca.example.net"}} {
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(int64(i + 1)), DNSNames: names},
			&x509.Certificate{SerialNumber: big.NewInt(9)}, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	path := filepath.Join(t.TempDir(), "fullchain.pem")
	os.WriteFile(path, chain, 0o600)
	if names, err := namesInCert(path); err != nil || !slices.Equal(names, []string{"www.example.com", "example.com"}) {
		t.Errorf("names %v, %v", names, err)
	}
	os.WriteFile(path, []byte("not a certificate\n"), 0o600)
	if _, err := namesInCert(path); err == nil {
		t.Error("a damaged file gave no error")
	}
}

func TestListOfHostnames(t *testing.T) {
	for want, names := range map[string][]string{
		"http://a.example.com/":                                                  {"a.example.com"},
		"http://a.example.com/ and http://b.example.com/":                        {"a.example.com", "b.example.com"},
		"http://a.example.com/, http://b.example.com/ and http://c.example.com/": {"a.example.com", "b.example.com", "c.example.com"},
	} {
		if got := list(hosts(t, names...), "http://", "/"); got != want {
			t.Errorf("list = %q, want %q", got, want)
		}
	}
}

// No certificate exists in these tests, so a redirect is only saved and
// nothing outside the test's folders is touched.
func TestRedirectsOverTheSocket(t *testing.T) {
	srv, w := server(t)
	repo, _ := ids.ParseRepo("you/shop")
	branch, _ := ids.ParseBranch("main")
	for _, name := range []string{"www.example.com", "other.example.com"} {
		if _, err := w.store.Create(hosts(t, name)[0], repo, branch, project(t), "ssh-ed25519 AAAA"); err != nil {
			t.Fatal(err)
		}
	}
	old := hasCert
	hasCert = func(h ids.Hostname) bool { return h.String() == "byhand.example.com" }
	t.Cleanup(func() { hasCert = old })

	refused := []struct{ body, want string }{
		{`{"hostname": "www.example.com"}`, "give one hostname"},
		{`{"hostname": "www.example.com", "add": "a.example.com", "remove": "b.example.com"}`, "give one hostname"},
		{`{"hostname": "www.example.com", "add": "*.example.com"}`, "invalid URL"},
		{`{"hostname": "www.example.com", "add": "x.example.com; reboot"}`, "invalid URL"},
		{`{"hostname": "none.example.com", "add": "example.com"}`, "no deployment at none.example.com"},
		// The wrong way round, or a hostname that is taken.
		{`{"hostname": "example.com", "add": "www.example.com"}`, "no deployment at example.com"},
		{`{"hostname": "www.example.com", "add": "www.example.com"}`, "is the URL of a deployment"},
		{`{"hostname": "www.example.com", "add": "other.example.com"}`, "is the URL of a deployment"},
		{`{"hostname": "www.example.com", "add": "byhand.example.com"}`, "certbot delete --cert-name byhand.example.com"},
		{`{"hostname": "www.example.com", "remove": "example.com"}`, "does not redirect to www.example.com"},
	}
	for _, c := range refused {
		if status, text := post(t, srv, api.Redirect, c.body); status != http.StatusBadRequest || !strings.Contains(text, c.want) {
			t.Errorf("%s: %d %q, want %q", c.body, status, text, c.want)
		}
	}

	add := `{"hostname": "www.example.com", "add": "example.com"}`
	for range 2 { // adding it again changes nothing
		if status, text := post(t, srv, api.Redirect, add); status != http.StatusOK || !strings.Contains(text, `"redirects":["example.com"]`) || !strings.Contains(text, `"live":false`) {
			t.Fatalf("add: %d %s", status, text)
		}
	}
	if _, text := post(t, srv, api.Redirect, `{"hostname": "www.example.com", "add": "aaa.example.org"}`); !strings.Contains(text, `"redirects":["aaa.example.org","example.com"]`) {
		t.Errorf("a second redirect: %s", text)
	}
	if _, text := post(t, srv, api.Status, `{"hostname": "www.example.com"}`); !strings.Contains(text, `"redirects":["aaa.example.org","example.com"]`) {
		t.Errorf("status: %s", text)
	}
	// A redirect belongs to one deployment, and cannot become a URL.
	if status, text := post(t, srv, api.Redirect, `{"hostname": "other.example.com", "add": "example.com"}`); status != http.StatusBadRequest ||
		!strings.Contains(text, "sudo berth redirect remove www.example.com example.com") {
		t.Errorf("a redirect of two deployments: %d %q", status, text)
	}
	if status, text := post(t, srv, api.Create, `{"repo": "you/shop", "hostname": "example.com"}`); status != http.StatusBadRequest ||
		!strings.Contains(text, "example.com redirects to www.example.com") {
		t.Errorf("a deployment at a redirect: %d %q", status, text)
	}
	// Not while a deploy runs: it reads the redirects when it starts.
	w.lock("www.example.com")
	if status, text := post(t, srv, api.Redirect, `{"hostname": "www.example.com", "remove": "example.com"}`); status != http.StatusBadRequest || !strings.Contains(text, "in progress") {
		t.Errorf("during a deploy: %d %q", status, text)
	}
	w.unlock("www.example.com")
	if status, text := post(t, srv, api.Redirect, `{"hostname": "www.example.com", "remove": "example.com"}`); status != http.StatusOK || !strings.Contains(text, `"redirects":["aaa.example.org"]`) {
		t.Errorf("remove: %d %s", status, text)
	}
	// The state file survives a restart with the redirects in it.
	if d, err := w.deployment("www.example.com"); err != nil || len(d.redirects) != 1 || d.redirects[0].String() != "aaa.example.org" {
		t.Errorf("loaded %v, %v", d.redirects, err)
	}
}

func TestOnlyTheCommandLineChangesRedirects(t *testing.T) {
	agent, _ := serverFor(t, &caller{source: "mcp"})
	if status, text := post(t, agent, api.Redirect, `{"hostname": "a.example.com", "add": "b.example.com"}`); status != http.StatusForbidden ||
		!strings.Contains(text, "only available on the server's command line") {
		t.Errorf("an agent got %d %q; want 403", status, text)
	}
	remote, _ := serverFor(t, &caller{source: "remote-deploy", deployOnly: true})
	if status, _ := post(t, remote, api.Redirect, `{"hostname": "a.example.com", "add": "b.example.com"}`); status != http.StatusForbidden {
		t.Errorf("a remote-deploy key got %d; want 403", status)
	}
}
