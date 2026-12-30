//go:build linux

package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/envfile"
)

// Every command gets a fixed environment, so nothing from the worker's own
// environment can change what git or Docker do, and .env always wins when
// Compose resolves a variable.
const pathEnv = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// sshCommand is how git reaches GitHub. Git hands this string to a shell, so
// it is a constant: no hostname, path or other input is ever added to it.
// The shell reads the path of the deploy key from an environment variable
// that gitCmd sets. ssh accepts only the host keys pinned by "berth setup".
const sshCommand = `ssh -F /dev/null -i "$BERTH_DEPLOY_KEY" -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes` +
	" -o ConnectTimeout=20 -o ServerAliveInterval=15 -o ServerAliveCountMax=4" +
	" -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=" + config.KnownHosts

// gitUser is the uid and gid of berth-git, which fetches code and owns the
// checkouts.
type gitUser struct{ uid, gid uint32 }

func lookupGitUser() (gitUser, error) {
	u, err := user.Lookup(config.GitUser)
	if err != nil {
		return gitUser{}, fmt.Errorf("the system user %s is missing; run \"sudo berth setup\"", config.GitUser)
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil || uid == 0 {
		return gitUser{}, fmt.Errorf("unexpected ids for user %s", config.GitUser)
	}
	return gitUser{uint32(uid), uint32(gid)}, nil
}

// rootCmd prepares a command that runs as root. Arguments are passed as they
// are, never through a shell.
func rootCmd(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = []string{
		pathEnv, "HOME=/root", "LC_ALL=C.UTF-8", "DOCKER_CLI_HINTS=false",
		// Without this, every build attaches a new provenance record, the
		// image changes even when the code did not, and Compose restarts
		// the app on a redeploy that changed nothing.
		"BUILDX_NO_DEFAULT_ATTESTATIONS=1",
		// Buildx would otherwise run git as root in the checkout, which
		// belongs to berth-git. Git refuses, and the build log gets a
		// warning about it.
		"BUILDX_GIT_INFO=false",
	}
	// Stop helpers such as buildx or ssh together with the command.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

// gitCmd prepares a git command that runs in a deployment's checkout as
// berth-git, with no extra groups.
func gitCmd(ctx context.Context, u gitUser, deploymentDir string, args ...string) *exec.Cmd {
	cmd := rootCmd(ctx, repoDir(deploymentDir), "git", args...)
	cmd.Env = []string{
		pathEnv, "HOME=/nonexistent", "LC_ALL=C.UTF-8", "GIT_TERMINAL_PROMPT=0",
		"GIT_SSH_COMMAND=" + sshCommand,
		"BERTH_DEPLOY_KEY=" + keyPath(deploymentDir),
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: u.uid, Gid: u.gid}
	return cmd
}

// run runs a command with all its output going to out. The error names the
// command but holds none of its output.
func run(cmd *exec.Cmd, out io.Writer) error {
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", commandName(cmd), err)
	}
	return nil
}

// runQuiet runs a setup command whose output holds no secrets, and puts that
// output into the error if it fails.
func runQuiet(cmd *exec.Cmd) error {
	out := &tail{max: 4096}
	if err := run(cmd, out); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

// commandName is the program and its first non-option words, such as
// "docker compose build".
func commandName(cmd *exec.Cmd) string {
	words := []string{filepath.Base(cmd.Path)}
	skip := false
	for _, a := range cmd.Args[1:] {
		switch {
		case skip:
			skip = false
		case a == "-p" || a == "-f" || a == "--progress" || a == "--ansi":
			skip = true
		case strings.HasPrefix(a, "-"):
		default:
			words = append(words, a)
		}
		if len(words) == 3 {
			break
		}
	}
	return strings.Join(words, " ")
}

// tail keeps the end of a stream.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
	cut bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.cut = true
	}
	return len(p), nil
}

// String returns what was kept. If the start was cut off, the first, partial
// line goes too, so that half a secret cannot slip past the masker.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.buf
	if t.cut {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		} else {
			b = nil
		}
	}
	return string(b)
}

// lastLines returns the last n lines of s.
func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// berth-git owns the checkout, so root reaches into a deployment folder only
// through os.Root, which refuses any path or symlink that leads outside.

func repoDir(deploymentDir string) string { return filepath.Join(deploymentDir, "repo") }

func keyPath(deploymentDir string) string { return filepath.Join(deploymentDir, "deploy_key") }

// readRepoFile reads a file from the checkout, or returns nil if there is
// none.
func readRepoFile(projectDir, name string) ([]byte, error) {
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open("repo/" + name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

// envOwner is the uid that must own .env: root. Tests, which do not run as
// root, change it.
var envOwner uint32 = 0

// The two files with secrets in a deployment folder. Both belong to root and
// are readable by root only.
const (
	// envPath is the .env that Compose reads at the next deploy.
	envPath = "repo/.env"
	// deployedEnvPath is a copy of .env as it was when the running containers
	// were started. Their output can contain those values even after
	// "berth env" has changed them, so logs are masked with both. It sits
	// outside the checkout, where no Docker build can pick it up.
	deployedEnvPath = "env.deployed"
)

func readEnv(projectDir string) (map[string]string, error) {
	return readEnvFile(projectDir, envPath)
}

func writeEnv(projectDir string, vars map[string]string) error {
	return writeEnvFile(projectDir, envPath, vars)
}

// logMasker masks everything the deployment's containers may know: the values
// in .env and the ones they were started with.
func logMasker(projectDir string) (*envfile.Masker, error) {
	current, err := readEnv(projectDir)
	if err != nil {
		return nil, err
	}
	deployed, err := readEnvFile(projectDir, deployedEnvPath)
	if err != nil {
		return nil, err
	}
	return envfile.NewMasker(current, deployed), nil
}

// readEnvFile reads one of the two files. A missing file is an empty one.
func readEnvFile(projectDir, rel string) (map[string]string, error) {
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// os.Root follows symlinks that stay inside the project folder, so look
	// at the entry itself first.
	entry, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	notOurs := fmt.Errorf("%s is not a regular file owned by root; Berth did not write it", filepath.Base(rel))
	if st, ok := entry.Sys().(*syscall.Stat_t); !ok || !entry.Mode().IsRegular() || st.Uid != envOwner {
		return nil, notOurs
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Make sure the file that was opened is the one that was checked.
	if info, err := f.Stat(); err != nil || !os.SameFile(entry, info) {
		return nil, notOurs
	}
	data, err := io.ReadAll(io.LimitReader(f, envfile.MaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > envfile.MaxFile {
		return nil, fmt.Errorf("%s is larger than 1 MB, which Berth never writes; repair it by hand", filepath.Base(rel))
	}
	return envfile.Parse(data)
}

// writeEnvFile replaces one of the two files: a new root-only file, renamed
// into place.
func writeEnvFile(projectDir, rel string, vars map[string]string) error {
	data, err := envfile.Format(vars)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := rel + ".berth-tmp"
	root.Remove(tmp) // left over from a crash
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

var probeClient = &http.Client{
	Timeout: 5 * time.Second,
	// A redirect is an answer; don't follow it away from the app.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// probe requests the app's home page on its local port. Any response below
// 500 counts as healthy.
func probe(ctx context.Context, port int) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/", nil)
	if err != nil {
		return false
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500
}
