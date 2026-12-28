// Package nginx generates Berth's nginx config files and puts them in
// place. Every change is tested with "nginx -t" before nginx reloads, and a
// file that fails the test is taken out again, so a bad config never reaches
// the running server or the other sites.
package nginx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/receter/berth/internal/ids"
)

const (
	confDir = "/etc/nginx/conf.d"
	// DefaultPath holds the servers that drop requests for unknown names.
	// Deployment files are named berth-<hostname>.conf, so this cannot clash.
	DefaultPath = confDir + "/berth.conf"
	// AcmeDir is where Certbot puts Let's Encrypt challenge files. nginx
	// must be able to read it.
	AcmeDir = "/var/lib/berth/acme"
	certDir = "/etc/letsencrypt/live"
)

// SitePath is the config file of a deployment.
func SitePath(host ids.Hostname) string {
	return filepath.Join(confDir, "berth-"+host.String()+".conf")
}

// CertPath is where Certbot keeps the certificate of a hostname.
func CertPath(host ids.Hostname) string {
	return filepath.Join(certDir, host.String(), "fullchain.pem")
}

const header = "# Managed by Berth. Changes are overwritten at the next deploy.\n"

// ChallengeSite is the config of a deployment before it has a certificate: it
// serves the Let's Encrypt challenge over HTTP and nothing else.
func ChallengeSite(host ids.Hostname) string {
	return header + `server {
    listen 80;
    listen [::]:80;
    server_name ` + host.String() + `;

    location /.well-known/acme-challenge/ {
        root ` + AcmeDir + `;
    }
    location / {
        return 404;
    }
}
`
}

// Site is the config of a deployment with a certificate. It forwards traffic to
// the app on 127.0.0.1, not localhost: that name can resolve to IPv6, where
// the app is not listening.
func Site(host ids.Hostname, port int) string {
	h := host.String()
	// "listen ... http2" is what nginx 1.24 on Ubuntu 24.04 understands; the
	// separate "http2 on" arrived in 1.25.1.
	return header + `server {
    listen 80;
    listen [::]:80;
    server_name ` + h + `;

    location /.well-known/acme-challenge/ {
        root ` + AcmeDir + `;
    }
    location / {
        return 301 https://$host$request_uri;
    }
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name ` + h + `;

    ssl_certificate     ` + certDir + `/` + h + `/fullchain.pem;
    ssl_certificate_key ` + certDir + `/` + h + `/privkey.pem;

    client_max_body_size 50M;

    location / {
        proxy_pass http://127.0.0.1:` + strconv.Itoa(port) + `;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection 'upgrade';
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_cache_bypass $http_upgrade;
    }
}
`
}

// Default is the config that drops requests for names without a deployment.
// The wildcard DNS record sends every subdomain here, so without it an
// unknown name would be answered by whichever site nginx lists first.
//
// Another site may already be the default for port 80, as Ubuntu's own
// default site is. Two defaults for one port are an error, so port80 says
// whether to claim it.
func Default(port80 bool) string {
	s := "# Managed by Berth. Rewritten by \"berth setup\".\n"
	if port80 {
		s += `server {
    listen 80 default_server;
    listen [::]:80 default_server;
    server_name _;
    return 444;
}

`
	}
	// The same options as in the deployment files: nginx warns when two servers
	// describe one port differently.
	return s + `server {
    listen 443 ssl http2 default_server;
    listen [::]:443 ssl http2 default_server;
    server_name _;
    ssl_reject_handshake on;
}
`
}

// One change at a time: each is a write, a test of the whole config and a
// reload.
var mu sync.Mutex

// Install puts a config file in place, tests the whole nginx configuration
// and reloads nginx. If the test fails, the previous file comes back and
// nginx keeps running as it was. The returned output is what nginx printed.
func Install(ctx context.Context, path, content string) (output string, err error) {
	mu.Lock()
	defer mu.Unlock()
	old, err := os.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if existed && string(old) == content {
		return "", nil
	}
	if err := write(path, content); err != nil {
		return "", err
	}
	if out, err := command(ctx, "nginx", "-t"); err != nil {
		if existed {
			err = errors.Join(err, write(path, string(old)))
		} else {
			err = errors.Join(err, os.Remove(path))
		}
		return out, fmt.Errorf("nginx rejected the new config, so the previous one is still in use: %w", err)
	}
	return command(ctx, "systemctl", "reload", "nginx")
}

// Remove takes a config file away and reloads nginx. A file that is not
// there is not an error.
func Remove(ctx context.Context, path string) (output string, err error) {
	mu.Lock()
	defer mu.Unlock()
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if out, err := command(ctx, "nginx", "-t"); err != nil {
		return out, fmt.Errorf("nginx -t failed after removing %s, so nginx was not reloaded: %w", filepath.Base(path), err)
	}
	return command(ctx, "systemctl", "reload", "nginx")
}

// write replaces a file by renaming a new one over it. The temporary name
// does not end in .conf, so nginx never loads it.
func write(path, content string) error {
	tmp := path + ".berth-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func command(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C.UTF-8"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(out.String()), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(out.String()), nil
}
