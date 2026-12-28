package nginx

import (
	"os"
	"strings"
	"testing"

	"github.com/receter/berth/internal/ids"
)

func host(t *testing.T, s string) ids.Hostname {
	t.Helper()
	h, err := ids.ParseHostname(s)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// wellFormed checks what every generated file must satisfy.
func wellFormed(t *testing.T, conf string) {
	t.Helper()
	if strings.Count(conf, "{") != strings.Count(conf, "}") {
		t.Errorf("unbalanced braces:\n%s", conf)
	}
	for i, line := range strings.Split(conf, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasSuffix(trimmed, "{") || trimmed == "}" {
			continue
		}
		if !strings.HasSuffix(trimmed, ";") {
			t.Errorf("line %d does not end a directive: %q", i+1, line)
		}
	}
	if strings.Contains(conf, "localhost") {
		t.Error("the config uses localhost, which can resolve to IPv6")
	}
}

func TestSite(t *testing.T) {
	conf := Site(host(t, "troopers.spacequests.io"), 20007)
	wellFormed(t, conf)
	for _, want := range []string{
		"server_name troopers.spacequests.io;",
		"listen 80;", "listen [::]:80;",
		"listen 443 ssl http2;", "listen [::]:443 ssl http2;",
		"root /var/lib/berth/acme;",
		"return 301 https://$host$request_uri;",
		"ssl_certificate     /etc/letsencrypt/live/troopers.spacequests.io/fullchain.pem;",
		"ssl_certificate_key /etc/letsencrypt/live/troopers.spacequests.io/privkey.pem;",
		"client_max_body_size 50M;",
		"proxy_pass http://127.0.0.1:20007;",
		"proxy_http_version 1.1;",
		"proxy_set_header Upgrade $http_upgrade;",
		"proxy_set_header Connection 'upgrade';",
		"proxy_set_header Host $host;",
		"proxy_set_header X-Forwarded-Proto $scheme;",
	} {
		if !strings.Contains(conf, want) {
			t.Errorf("missing %q in:\n%s", want, conf)
		}
	}
	if got := strings.Count(conf, "server_name troopers.spacequests.io;"); got != 2 {
		t.Errorf("server_name appears %d times, want 2", got)
	}
	if strings.Contains(conf, "default_server") || strings.Contains(conf, "http2 on") {
		t.Errorf("unexpected directive in:\n%s", conf)
	}
}

func TestChallengeSite(t *testing.T) {
	conf := ChallengeSite(host(t, "troopers.spacequests.io"))
	wellFormed(t, conf)
	for _, want := range []string{"listen 80;", "server_name troopers.spacequests.io;", "root /var/lib/berth/acme;", "return 404;"} {
		if !strings.Contains(conf, want) {
			t.Errorf("missing %q in:\n%s", want, conf)
		}
	}
	// No certificate yet, so nothing may mention TLS or send visitors to HTTPS.
	for _, bad := range []string{"443", "ssl", "301", "proxy_pass"} {
		if strings.Contains(conf, bad) {
			t.Errorf("the challenge config contains %q:\n%s", bad, conf)
		}
	}
}

func TestDefault(t *testing.T) {
	both := Default(true)
	wellFormed(t, both)
	for _, want := range []string{"listen 80 default_server;", "return 444;", "listen 443 ssl http2 default_server;", "ssl_reject_handshake on;"} {
		if !strings.Contains(both, want) {
			t.Errorf("missing %q in:\n%s", want, both)
		}
	}
	only443 := Default(false)
	wellFormed(t, only443)
	if strings.Contains(only443, "listen 80") || strings.Contains(only443, "[::]:80") {
		t.Errorf("port 80 is claimed although another site is its default:\n%s", only443)
	}
	if !strings.Contains(only443, "ssl_reject_handshake on;") {
		t.Errorf("unknown names are not dropped on 443:\n%s", only443)
	}
}

func TestPaths(t *testing.T) {
	h := host(t, "isdf.spacequests.io")
	if got := SitePath(h); got != "/etc/nginx/conf.d/berth-isdf.spacequests.io.conf" {
		t.Errorf("SitePath = %q", got)
	}
	// A hostname always has a dot, so no deployment can overwrite the
	// default config.
	if !strings.HasSuffix(DefaultPath, "/berth.conf") || SitePath(h) == DefaultPath {
		t.Errorf("DefaultPath = %q", DefaultPath)
	}
	if got := CertPath(h); got != "/etc/letsencrypt/live/isdf.spacequests.io/fullchain.pem" {
		t.Errorf("CertPath = %q", got)
	}
}

// TestDumpConfigs writes the generated files to a folder, so they can be
// checked with a real "nginx -t". It does nothing unless asked to.
func TestDumpConfigs(t *testing.T) {
	dir := os.Getenv("BERTH_DUMP_NGINX")
	if dir == "" {
		t.Skip("BERTH_DUMP_NGINX is not set")
	}
	files := map[string]string{
		"berth.conf":           Default(true),
		"berth-443only.txt":    Default(false),
		"berth-live.conf":      Site(host(t, "live.example.com"), 20000),
		"berth-challenge.conf": ChallengeSite(host(t, "new.example.com")),
	}
	for name, content := range files {
		if err := os.WriteFile(dir+"/"+name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
