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

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/client"
	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/nginx"
	"github.com/receter/berth/internal/rootfile"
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

// ErrBusy means that setup changed nothing, because a deploy is running.
var ErrBusy = errors.New("a deploy is running")

// checkIdle returns ErrBusy while a deploy is running. Setup restarts the
// worker, which would stop that deploy halfway. A workflow can start one at
// any time, so whoever updates Berth may not know about it. If no worker
// answers, there is nothing to stop.
func checkIdle() error {
	answer := make(chan []string, 1)
	go func() {
		var running []string
		if list, err := client.Call[api.ListResponse](api.List, struct{}{}); err == nil {
			for _, d := range list.Deployments {
				if d.Health == api.HealthDeploying {
					running = append(running, d.Hostname)
				}
			}
		}
		answer <- running
	}()
	select {
	case running := <-answer:
		if len(running) > 0 {
			return fmt.Errorf("%w for %s, and restarting Berth would stop it halfway. Nothing was changed; run this again when the deploy has finished", ErrBusy, strings.Join(running, ", "))
		}
	case <-time.After(15 * time.Second):
		// A worker that does not answer cannot be waited for.
	}
	return nil
}

// Run sets Berth up, or repairs and restarts it. It is safe to run again:
// settings, deployments and running apps are left alone.
//
// It asks no questions, so it also works when the installer is piped into a
// shell.
func Run(out io.Writer, version string) error {
	if os.Geteuid() != 0 {
		return errors.New("setup needs root: run it with sudo")
	}
	// Before anything is changed, so that the installer can put the
	// previous version back without a restart.
	if err := checkIdle(); err != nil {
		return err
	}
	if _, err := os.Stat(config.Binary); err != nil {
		return fmt.Errorf("berth must be installed as %s before setup; install.sh does that", config.Binary)
	}
	var missing []string
	for _, tool := range []string{"docker", "git", "ssh", "ssh-keygen", "useradd", "usermod", "groupadd", "systemctl", "nginx", "certbot"} {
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

	for _, dir := range []string{filepath.Dir(config.KnownHosts), config.StateDir, nginx.AcmeDir, config.ProjectsDir} {
		if err := makeDir(dir); err != nil {
			return err
		}
	}
	// The worker's socket belongs to this group. The two users below are
	// its members, so that they can connect.
	if _, err := user.LookupGroup(config.Group); err != nil {
		if err := command("groupadd", "--system", config.Group); err != nil {
			return err
		}
	}
	// berth-mcp runs the MCP server when an agent connects over SSH, and
	// berth-deploy deploys one deployment when a remote-deploy key connects.
	// Each needs a shell for sshd to start that command with, but every key
	// in its list is restricted to it. The home folder and the list belong
	// to root, so the user cannot change them. The password field "*" means
	// no password works, while keys still do.
	for _, u := range []struct{ name, home, keys, command string }{
		{config.McpUser, config.McpHome, config.McpAuthorizedKeys, "berth mcp-key"},
		{config.DeployUser, config.DeployHome, config.DeployAuthorizedKeys, "berth remote-deploy"},
	} {
		if _, err := user.Lookup(u.name); err != nil {
			if err := command("useradd", "--system", "--user-group", "--no-create-home",
				"--home-dir", u.home, "--shell", "/bin/sh", "--password", "*", u.name); err != nil {
				return err
			}
		}
		// Also for a user that an older version created without the group.
		if err := command("usermod", "--append", "--groups", config.Group, u.name); err != nil {
			return err
		}
		if err := makeDir(filepath.Dir(u.keys)); err != nil {
			return err
		}
		if _, err := os.Stat(u.keys); errors.Is(err, fs.ErrNotExist) {
			if err := rootfile.Write(u.keys, "# Managed by Berth. Change this list with \""+u.command+"\", not by hand.\n"); err != nil {
				return err
			}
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
	if err := rootfile.Write(config.KnownHosts, KnownHosts()); err != nil {
		return err
	}
	if err := rootfile.Write(unitPath, unit); err != nil {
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
  Projects  %s
%s
The provider's firewall should allow TCP 22, 80 and 443 and nothing else.

To deploy a repo, point a DNS record for its URL to this server, then:

  sudo berth deploy <owner/repo>

To have URLs suggested, set the domain you use most:

  sudo berth config set default_domain <domain>

To let an agent such as Claude Code deploy, make a key for it on your dev
machine, allow that key here, say whose repos it may add, then connect:

  ssh-keygen -t ed25519 -N "" -C berth-mcp -f ~/.ssh/berth_mcp      (dev machine)
  sudo berth mcp-key add '<the line in ~/.ssh/berth_mcp.pub>'       (here)
  sudo berth config set allowed_owners <your GitHub user or org>    (here)
  claude mcp add --scope user berth -- ssh -T -i ~/.ssh/berth_mcp -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new %s@%s      (dev machine)

The last option lets the first connection trust this server's host key without
a question, which an agent could not answer. Later changes of that key are
still refused.

To let a GitHub workflow deploy one deployment whenever its branch is pushed,
see "Deploy from a GitHub workflow" in the README, or:

  sudo berth remote-deploy
`, version, unitName, config.ProjectsDir, nginxNote, config.McpUser, address)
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
	if err := rootfile.Write(renewalHookPath, renewalHook); err != nil {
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
