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
	"path/filepath"
	"strings"
	"time"

	"github.com/receter/berth/internal/config"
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
// Stage 1 sets up the worker only. The Let's Encrypt email and first domain
// (stage 2) and WireGuard, the berth user and the MCP service (stage 4) are
// added with the features that need them.
func Run(out io.Writer, version string) error {
	if os.Geteuid() != 0 {
		return errors.New("setup needs root: run it with sudo")
	}
	if _, err := os.Stat(config.Binary); err != nil {
		return fmt.Errorf("berth must be installed as %s before setup; install.sh does that", config.Binary)
	}
	var missing []string
	for _, tool := range []string{"docker", "git", "ssh", "ssh-keygen", "useradd", "userdel", "systemctl"} {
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

	for _, dir := range []string{filepath.Dir(config.Path), config.StateDir} {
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
	if err := makeDir(cfg.ProjectsDir); err != nil {
		return err
	}
	if err := writeFile(config.KnownHosts, KnownHosts()); err != nil {
		return err
	}
	if err := writeFile(unitPath, unit); err != nil {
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

	fmt.Fprintf(out, `Berth %s is set up and the worker is running.

  Service   %s
  Config    %s
  Projects  %s

Add a project with:

  sudo berth create <name> git@github.com:<owner>/<repo>.git <hostname>
`, version, unitName, config.Path, cfg.ProjectsDir)
	return nil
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
