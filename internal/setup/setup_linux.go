//go:build linux

package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/nginx"
)

const (
	unitName = "berth-worker.service"
	unitPath = "/etc/systemd/system/" + unitName
	unit     = `[Unit]
Description=Berth worker (deploys Docker Compose projects)
Documentation=https://github.com/receter/berth
After=network-online.target docker.service
Wants=network-online.target docker.service

[Service]
ExecStart=` + config.Binary + ` worker
Restart=on-failure
RestartSec=2
RuntimeDirectory=berth
RuntimeDirectoryMode=0755

[Install]
WantedBy=multi-user.target
`
)

// Run sets Berth up, or repairs and restarts it. It is safe to run again:
// the config file, projects and running apps are left alone.
//
// It asks no questions, so it also works when the installer is piped into a
// shell. The berth-mcp user and the MCP server arrive in stage 4.
func Run(out io.Writer, version string) error {
	if os.Geteuid() != 0 {
		return errors.New("setup needs root: run it with sudo")
	}
	if _, err := os.Stat(config.Binary); err != nil {
		return fmt.Errorf("berth must be installed as %s before setup; install.sh does that", config.Binary)
	}
	var missing []string
	for _, tool := range []string{"docker", "git", "ssh", "ssh-keygen", "useradd", "systemctl", "nginx", "certbot"} {
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("these programs are missing: %s. install.sh installs them", strings.Join(missing, ", "))
	}
	if err := command("docker", "compose", "version"); err != nil {
		return errors.New("the Docker Compose plugin is missing (\"docker compose version\" fails). install.sh installs it")
	}

	for _, dir := range []string{filepath.Dir(config.Path), config.StateDir, nginx.AcmeDir} {
		if err := makeDir(dir); err != nil {
			return err
		}
	}
	if _, err := os.Stat(config.Path); errors.Is(err, fs.ErrNotExist) {
		if err := writeFile(config.Path, config.Default); err != nil {
			return err
		}
	}
	cfg, err := config.Load(config.Path)
	if err != nil {
		return fmt.Errorf("%s: %w", config.Path, err)
	}
	// berth-mcp runs the MCP server when an agent connects over SSH. It needs
	// a shell for sshd to start that command with, but every key in its
	// list is restricted to it. The home folder and the list belong to root,
	// so the user cannot change them. The password field "*" means no
	// password works, while keys still do.
	if _, err := user.Lookup(config.McpUser); err != nil {
		if err := command("useradd", "--system", "--user-group", "--no-create-home",
			"--home-dir", config.McpHome, "--shell", "/bin/sh", "--password", "*", config.McpUser); err != nil {
			return err
		}
	}
	if err := makeDir(filepath.Dir(config.McpAuthorizedKeys)); err != nil {
		return err
	}
	if _, err := os.Stat(config.McpAuthorizedKeys); errors.Is(err, fs.ErrNotExist) {
		if err := writeFile(config.McpAuthorizedKeys, "# Managed by Berth. Change this list with \"berth mcp-key\", not by hand.\n"); err != nil {
			return err
		}
	}
	// berth-git fetches code and owns the checkouts. It cannot log in and
	// has no home folder.
	if _, err := user.Lookup(config.GitUser); err != nil {
		if err := command("useradd", "--system", "--user-group", "--no-create-home",
			"--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", config.GitUser); err != nil {
			return err
		}
	}
	if err := makeDir(cfg.ProjectsDir); err != nil {
		return err
	}
	if err := writeFile(config.KnownHosts, KnownHosts()); err != nil {
		return err
	}
	if err := writeFile(unitPath, unit); err != nil {
		return err
	}
	nginxNote, err := setupNginx()
	if err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--quiet", unitName}, {"restart", unitName}} {
		if err := command("systemctl", args...); err != nil {
			return err
		}
	}
	if err := waitForWorker(10 * time.Second); err != nil {
		return err
	}

	address := "<this server>"
	if public := config.PublicAddresses(); len(public) > 0 {
		address = public[0]
	}
	fmt.Fprintf(out, `Berth %s is set up and the worker is running.

  Service   %s
  Config    %s
  Projects  %s
%s
The provider's firewall should allow TCP 22, 80 and 443 and nothing else.

To deploy a repo, point a DNS record for its URL to this server, then:

  sudo berth deploy <owner/repo>

To have URLs suggested, set the domain you use most:

  sudo berth config set default_domain <domain>

To let an agent such as Claude Code deploy, make a key for it on your dev
machine, allow that key here, then connect:

  ssh-keygen -t ed25519 -N "" -C berth-mcp -f ~/.ssh/berth_mcp      (dev machine)
  sudo berth mcp-key add '<the line in ~/.ssh/berth_mcp.pub>'       (here)
  claude mcp add --scope user berth -- ssh -T -i ~/.ssh/berth_mcp -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new %s@%s      (dev machine)

The last option lets the first connection trust this server's host key without
a question, which an agent could not answer. Later changes of that key are
still refused.
`, version, unitName, config.Path, cfg.ProjectsDir, nginxNote, config.McpUser, address)
	return nil
}

const (
	renewalHookPath = "/etc/letsencrypt/renewal-hooks/deploy/berth-reload-nginx"
	renewalHook     = `#!/bin/sh
# Written by "berth setup". Certbot runs this after renewing a certificate,
# so that nginx starts using it.
systemctl reload nginx
`
)

// setupNginx makes nginx drop requests for names without a project and
// reload after certificate renewals. It leaves existing sites alone; if one
// of them is already the default for port 80, the returned note says what
// that means and how to change it.
func setupNginx() (note string, err error) {
	if err := command("systemctl", "enable", "--quiet", "--now", "nginx"); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if out, err := nginx.Install(ctx, nginx.DefaultPath, nginx.Default(true)); err != nil {
		if !strings.Contains(out, "duplicate default server") {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		if out, err := nginx.Install(ctx, nginx.DefaultPath, nginx.Default(false)); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
		note = `
Note: another nginx site is the default for port 80, so plain HTTP requests
for unknown names get that site instead of being dropped. On a new server
this is Ubuntu's welcome page. To drop them, remove it and run setup again:

  sudo rm /etc/nginx/sites-enabled/default && sudo berth setup
`
	}
	if err := os.MkdirAll(filepath.Dir(renewalHookPath), 0o755); err != nil {
		return "", err
	}
	if err := writeFile(renewalHookPath, renewalHook); err != nil {
		return "", err
	}
	return note, os.Chmod(renewalHookPath, 0o755)
}

// command runs a fixed system command and puts its output into the error.
func command(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// makeDir creates a folder that everyone may enter, whatever root's umask
// is: deploy users must reach their project folder and the pinned host
// keys. A folder that already exists is left as it is.
func makeDir(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Chmod(dir, 0o755)
}

// writeFile replaces a root-owned file in a root-owned folder.
func writeFile(path, content string) error {
	tmp := path + ".berth-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// waitForWorker returns once the worker accepts connections.
func waitForWorker(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if c, err := net.DialTimeout("unix", config.Socket, time.Second); err == nil {
			c.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the worker did not start; see \"journalctl -u %s\"", unitName)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
