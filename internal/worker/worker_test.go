//go:build linux

package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/envfile"
	"github.com/receter/berth/internal/ids"
)

// These tests cover the worker's helpers. The worker itself needs root and a
// real server, and is tested there.

// project makes a deployment folder with a checkout folder, owned by whoever
// runs the tests.
func project(t *testing.T) string {
	t.Helper()
	old := envOwner
	envOwner = uint32(os.Getuid())
	t.Cleanup(func() { envOwner = old })
	dir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEnvRoundTrip(t *testing.T) {
	dir := project(t)
	if vars, err := readEnv(dir); err != nil || len(vars) != 0 {
		t.Fatalf("missing .env: %q, %v", vars, err)
	}
	want := map[string]string{"APP_PORT": "20000", "SECRET": `pa$$word "x" \n`}
	if err := writeEnv(dir, want); err != nil {
		t.Fatal(err)
	}
	// A second write replaces the first.
	want["OTHER"] = "value"
	if err := writeEnv(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := readEnv(dir)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("readEnv = %q, %v", got, err)
	}
	st, err := os.Stat(filepath.Join(dir, "repo", ".env"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf(".env mode = %v, %v; want 0600", st.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "repo")); len(entries) != 1 {
		t.Errorf("temporary files were left behind: %v", entries)
	}
	if err := writeEnv(dir, map[string]string{"A": "it's"}); err == nil {
		t.Error("an unsafe value was written")
	}
}

// After "berth env" changes a value, the app still runs with the old one
// until the next deploy. Logs must hide both.
func TestLogMaskerCoversDeployedValues(t *testing.T) {
	dir := project(t)
	old := map[string]string{"TOKEN": "old-token-value", "KEPT": "kept-secret-value"}
	if err := writeEnv(dir, old); err != nil {
		t.Fatal(err)
	}
	// Before any deploy there is no copy, and .env alone is used.
	m, err := logMasker(dir)
	if err != nil || m.Mask("old-token-value") != "********" {
		t.Fatalf("masker before a deploy: %v", err)
	}
	// A deploy records what the containers were started with.
	if err := writeEnvFile(dir, deployedEnvPath, old); err != nil {
		t.Fatal(err)
	}
	// Then one value is changed and another removed, without a deploy.
	if err := writeEnv(dir, map[string]string{"TOKEN": "new-token-value"}); err != nil {
		t.Fatal(err)
	}
	m, err = logMasker(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Mask("old-token-value new-token-value kept-secret-value plain"); got != "******** ******** ******** plain" {
		t.Errorf("Mask = %q", got)
	}
	st, err := os.Stat(filepath.Join(dir, "env.deployed"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("env.deployed mode = %v, %v; want 0600, outside the checkout", st.Mode().Perm(), err)
	}
	// A copy that is not Berth's own stops logs instead of going unmasked.
	os.Remove(filepath.Join(dir, "env.deployed"))
	os.Symlink("repo/.env", filepath.Join(dir, "env.deployed"))
	if _, err := logMasker(dir); err == nil {
		t.Error("logMasker accepted a symlinked env.deployed")
	}
}

// The deploy user owns the project folder and could plant symlinks in it.
// Root must never follow one out of the folder.
func TestEnvDoesNotFollowSymlinksOut(t *testing.T) {
	vars := map[string]string{"SECRET": "value-123"}

	t.Run("checkout folder replaced by a symlink", func(t *testing.T) {
		dir := project(t)
		outside := t.TempDir()
		os.Remove(filepath.Join(dir, "repo"))
		if err := os.Symlink(outside, filepath.Join(dir, "repo")); err != nil {
			t.Fatal(err)
		}
		if err := writeEnv(dir, vars); err == nil {
			t.Error("writeEnv followed the symlink")
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Errorf("files were written outside the project: %v", entries)
		}
		os.WriteFile(filepath.Join(outside, ".env"), []byte("SECRET='stolen'\n"), 0o600)
		if got, err := readEnv(dir); err == nil {
			t.Errorf("readEnv followed the symlink: %q", got)
		}
		os.WriteFile(filepath.Join(outside, ".env.example"), []byte("X=\n"), 0o600)
		if got, err := readRepoFile(dir, ".env.example"); err == nil {
			t.Errorf("readRepoFile followed the symlink: %q", got)
		}
	})

	t.Run(".env replaced by a symlink", func(t *testing.T) {
		dir := project(t)
		target := filepath.Join(t.TempDir(), "target")
		os.WriteFile(target, []byte("ORIGINAL='1'\n"), 0o600)
		if err := os.Symlink(target, filepath.Join(dir, "repo", ".env")); err != nil {
			t.Fatal(err)
		}
		if got, err := readEnv(dir); err == nil {
			t.Errorf("readEnv followed the symlink: %q", got)
		}
		// Writing replaces the symlink itself and leaves its target alone.
		if err := writeEnv(dir, vars); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(target); string(data) != "ORIGINAL='1'\n" {
			t.Errorf("the symlink target was overwritten: %q", data)
		}
		if got, err := readEnv(dir); err != nil || got["SECRET"] != "value-123" {
			t.Errorf("readEnv after replacing the symlink = %q, %v", got, err)
		}
	})

	t.Run(".env replaced by a symlink to a file inside the project", func(t *testing.T) {
		dir := project(t)
		os.WriteFile(filepath.Join(dir, "other"), []byte("A='1'\n"), 0o600)
		if err := os.Symlink("../other", filepath.Join(dir, "repo", ".env")); err != nil {
			t.Fatal(err)
		}
		if got, err := readEnv(dir); err == nil {
			t.Errorf("readEnv followed the symlink: %q", got)
		}
	})

	t.Run("temporary file planted as a symlink", func(t *testing.T) {
		dir := project(t)
		target := filepath.Join(t.TempDir(), "target")
		os.WriteFile(target, []byte("untouched"), 0o600)
		if err := os.Symlink(target, filepath.Join(dir, "repo", ".env.berth-tmp")); err != nil {
			t.Fatal(err)
		}
		if err := writeEnv(dir, vars); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(target); string(data) != "untouched" {
			t.Errorf("the symlink target was overwritten: %q", data)
		}
	})

	t.Run("file in the checkout that points outside", func(t *testing.T) {
		dir := project(t)
		if err := os.Symlink("/etc/passwd", filepath.Join(dir, "repo", ".env.example")); err != nil {
			t.Fatal(err)
		}
		if got, err := readRepoFile(dir, ".env.example"); err == nil {
			t.Errorf("readRepoFile followed the symlink and read %d bytes", len(got))
		}
	})
}

func TestEnvMustBelongToRoot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root")
	}
	dir := filepath.Join(t.TempDir(), "demo")
	os.MkdirAll(filepath.Join(dir, "repo"), 0o755)
	os.WriteFile(filepath.Join(dir, "repo", ".env"), []byte("A='1'\n"), 0o600)
	if got, err := readEnv(dir); err == nil {
		t.Errorf("readEnv accepted a file that root does not own: %q", got)
	}
}

func TestReadRepoFile(t *testing.T) {
	dir := project(t)
	if got, err := readRepoFile(dir, ".dockerignore"); got != nil || err != nil {
		t.Errorf("missing file = %q, %v; want nil, nil", got, err)
	}
	os.WriteFile(filepath.Join(dir, "repo", ".dockerignore"), nil, 0o644)
	if got, err := readRepoFile(dir, ".dockerignore"); got == nil || err != nil {
		t.Errorf("empty file = %v, %v; want an empty, non-nil slice", got, err)
	}
}

func TestTail(t *testing.T) {
	small := &tail{max: 100}
	small.Write([]byte("one\ntwo\n"))
	if got := small.String(); got != "one\ntwo\n" {
		t.Errorf("uncut tail = %q", got)
	}
	cut := &tail{max: 12}
	cut.Write([]byte("SECRETVALUE-first line\n"))
	cut.Write([]byte("second\nthird\n"))
	// The 12 bytes kept start inside a line; that partial line is dropped.
	if got := cut.String(); got != "third\n" {
		t.Errorf("cut tail = %q", got)
	}
	if got := lastLines("a\nb\nc\nd\n", 2); got != "c\nd" {
		t.Errorf("lastLines = %q", got)
	}
	if got := lastLines("a\n", 5); got != "a" {
		t.Errorf("lastLines = %q", got)
	}
}

func TestCommands(t *testing.T) {
	ctx := context.Background()
	d := &deployRun{}
	d.dep.Dir = "/srv/berth/isdf.spacequests.io"
	d.dep.project, _ = ids.ParseProject("isdf-spacequests-io")
	up := d.compose(ctx, "up", "--detach", "--remove-orphans")
	if got := commandName(up); got != "docker compose up" {
		t.Errorf("commandName = %q", got)
	}
	if got := strings.Join(up.Args, " "); !strings.Contains(got, "-p isdf-spacequests-io -f compose.yml up") || up.Dir != "/srv/berth/isdf.spacequests.io/repo" {
		t.Errorf("compose command = %q in %q", got, up.Dir)
	}
	git := d.git(ctx, gitUser{1000, 1000}, "fetch", "--depth", "1", "origin", "refs/heads/main")
	if got := commandName(git); !strings.HasPrefix(got, "git fetch") {
		t.Errorf("commandName = %q", got)
	}
	// Commands get a fixed environment and never the worker's own.
	t.Setenv("BERTH_TEST_LEAK", "x")
	env := strings.Join(append(append([]string{}, git.Env...), up.Env...), "\n")
	if strings.Contains(env, "BERTH_TEST_LEAK") {
		t.Error("the worker's environment leaks into commands")
	}
	// Git hands its ssh command to a shell. It must be the same constant
	// for every deployment; only the environment names the key.
	other := gitCmd(ctx, gitUser{1000, 1000}, "/srv/berth/other.example.com", "fetch")
	sshOf := func(cmd *exec.Cmd) (ssh, key string) {
		for _, e := range cmd.Env {
			if v, ok := strings.CutPrefix(e, "GIT_SSH_COMMAND="); ok {
				ssh = v
			}
			if v, ok := strings.CutPrefix(e, "BERTH_DEPLOY_KEY="); ok {
				key = v
			}
		}
		return ssh, key
	}
	ssh1, key1 := sshOf(git)
	ssh2, key2 := sshOf(other)
	if ssh1 != ssh2 || ssh1 != sshCommand || strings.Contains(ssh1, "isdf") || !strings.Contains(ssh1, `-i "$BERTH_DEPLOY_KEY"`) {
		t.Errorf("ssh command = %q and %q; want one constant", ssh1, ssh2)
	}
	if key1 != "/srv/berth/isdf.spacequests.io/deploy_key" || key2 != "/srv/berth/other.example.com/deploy_key" {
		t.Errorf("deploy keys = %q, %q", key1, key2)
	}
	if git.SysProcAttr.Credential == nil || git.SysProcAttr.Credential.Uid != 1000 || len(git.SysProcAttr.Credential.Groups) != 0 {
		t.Errorf("git does not run as berth-git alone: %+v", git.SysProcAttr.Credential)
	}
	if up.SysProcAttr.Credential != nil {
		t.Error("docker should run as root")
	}
}

func TestDescribeKeepsValuesOut(t *testing.T) {
	target, detail := describe(api.EnvRequest{
		Hostname: "a.example.com",
		Set:      map[string]string{"TOKEN": "s3cret-value", "bad name\n": "x"},
		Generate: []string{"SESSION"},
		Unset:    []string{"OLD"},
	})
	if target != "a.example.com" || detail != "set TOKEN; generate SESSION; unset OLD" {
		t.Errorf("describe = %q, %q", target, detail)
	}
	if target, _ := describe(api.Target{Hostname: "bad\nname"}); target != "(invalid)" {
		t.Errorf("an invalid hostname reached the audit log: %q", target)
	}
	target, detail = describe(api.CreateRequest{Repo: "o/r", Hostname: "a.example.com", Branch: "bad branch\n"})
	if target != "a.example.com" || detail != "o/r" {
		t.Errorf("describe(create) = %q, %q", target, detail)
	}
	if _, detail := describe(api.ConfigRequest{Key: "bad\nkey", Value: "x"}); detail != "" {
		t.Errorf("describe(config) = %q", detail)
	}
}

// A .env that is longer than Berth writes is not read in part.
func TestEnvThatIsTooLongIsRefused(t *testing.T) {
	dir := project(t)
	long := "# " + strings.Repeat("x", envfile.MaxFile) + "\nA='b'\n"
	if err := os.WriteFile(filepath.Join(dir, "repo", ".env"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	if vars, err := readEnv(dir); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("readEnv of a file that is too long = %v, %v", vars, err)
	}
}
