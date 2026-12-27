//go:build linux

package worker

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/envfile"
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/nginx"
	"github.com/receter/berth/internal/state"
)

func (w *Worker) create(ctx context.Context, req api.CreateRequest) (api.CreateResponse, error) {
	var none api.CreateResponse
	name, err := ids.ParseName(req.Name)
	if err != nil {
		return none, userError{err.Error()}
	}
	repo, err := ids.ParseRepo(req.Repo)
	if err != nil {
		return none, userError{err.Error()}
	}
	host, err := ids.ParseHostname(req.Hostname)
	if err != nil {
		return none, userError{err.Error()}
	}

	w.admin.Lock()
	defer w.admin.Unlock()

	domains, err := w.db.Domains()
	if err != nil {
		return none, err
	}
	if !onRegisteredDomain(host, domains) {
		registered := "none yet"
		if len(domains) > 0 {
			registered = strings.Join(domains, ", ")
		}
		return none, userErr("%s is not a registered domain or one level below one (registered: %s). Add a domain on the server with \"berth domain add <domain>\"", host, registered)
	}
	if err := pointsHere(ctx, host.String()); err != nil {
		return none, userErr("the hostname does not lead to this server: %v", err)
	}

	if _, err := w.db.Project(name.String()); err == nil {
		return none, userErr("a project named %q already exists", name)
	} else if !errors.Is(err, state.ErrNotFound) {
		return none, err
	}
	if owner, err := w.db.HostnameOwner(host.String()); err != nil {
		return none, err
	} else if owner != "" {
		return none, userErr("the hostname %s is already used by project %q", host, owner)
	}
	dir := filepath.Join(w.cfg.ProjectsDir, name.String())
	if _, err := os.Lstat(dir); err == nil {
		return none, userErr("%s already exists; move it away or pick another name", dir)
	}
	if _, err := user.Lookup(name.DeployUser()); err == nil {
		return none, userErr("the system user %s already exists; remove it or pick another name", name.DeployUser())
	}
	port, err := w.db.FreePort()
	if err != nil {
		return none, err
	}

	// From here on, a failure undoes what was created, and only that.
	userCreated, dirCreated, saved := false, false, false
	defer func() {
		if !saved {
			removeUserAndDir(name, dir, userCreated, dirCreated)
		}
	}()

	if err := runQuiet(rootCmd(ctx, "/", "useradd", "--system", "--user-group", "--no-create-home",
		"--home-dir", dir, "--shell", "/usr/sbin/nologin", name.DeployUser())); err != nil {
		return none, err
	}
	userCreated = true
	u, err := lookupDeployUser(name)
	if err != nil {
		return none, err
	}
	// No process has run as the new user yet, so plain root writes are safe
	// here. Later writes go through os.Root.
	for _, d := range []struct {
		path string
		mode os.FileMode
	}{{dir, 0o750}, {filepath.Join(dir, ".ssh"), 0o700}, {repoDir(dir), 0o755}} {
		if err := os.Mkdir(d.path, d.mode); err != nil {
			return none, err
		}
		dirCreated = true
		if err := os.Lchown(d.path, int(u.uid), int(u.gid)); err != nil {
			return none, err
		}
	}
	keyPath := filepath.Join(dir, ".ssh", "id_ed25519")
	if err := runQuiet(userCmd(ctx, u, dir, dir, "ssh-keygen", "-q", "-t", "ed25519", "-N", "",
		"-C", "berth-"+name.String(), "-f", keyPath)); err != nil {
		return none, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return none, err
	}
	pub, err := root.ReadFile(".ssh/id_ed25519.pub")
	root.Close()
	if err != nil {
		return none, err
	}
	publicKey := strings.TrimSpace(string(pub))

	if err := runQuiet(userCmd(ctx, u, dir, repoDir(dir), "git", "init", "--quiet", "--initial-branch", "main")); err != nil {
		return none, err
	}
	if err := runQuiet(userCmd(ctx, u, dir, repoDir(dir), "git", "remote", "add", "origin", repo.String())); err != nil {
		return none, err
	}
	if err := writeEnv(dir, map[string]string{
		envfile.AppPort:     strconv.Itoa(port),
		envfile.ProjectName: name.String(),
	}); err != nil {
		return none, err
	}
	if err := w.db.CreateProject(state.Project{
		Name: name.String(), Repo: repo.String(), Hostname: host.String(),
		Port: port, Dir: dir, PublicKey: publicKey,
	}); err != nil {
		return none, err
	}
	saved = true

	return api.CreateResponse{
		Name: name.String(), Repo: repo.String(), RepoSlug: repo.Slug(),
		Hostname: host.String(), Port: port, PublicKey: publicKey,
	}, nil
}

// removeUserAndDir deletes a project's system user and folder. remove uses
// it for both; a failed create uses it for whatever it had created so far.
func removeUserAndDir(name ids.Name, dir string, removeUser, removeDir bool) error {
	var errs []error
	if removeUser {
		// A fresh context: this must also run when the request was cancelled.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := runQuiet(rootCmd(ctx, "/", "userdel", name.DeployUser())); err != nil {
			errs = append(errs, err)
		}
	}
	if removeDir {
		// The folder name is the validated project name, so this cannot reach
		// outside the projects folder.
		if filepath.Base(dir) != name.String() || !filepath.IsAbs(dir) || filepath.Dir(dir) == "/" {
			errs = append(errs, fmt.Errorf("refusing to delete unexpected path %q", dir))
		} else if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		log.Printf("cleanup of %s: %v", name, err)
		return err
	}
	return nil
}

func (w *Worker) remove(ctx context.Context, req api.NameRequest) (struct{}, error) {
	w.admin.Lock()
	defer w.admin.Unlock()
	p, name, err := w.project(req.Name)
	if err != nil {
		return struct{}{}, err
	}
	if !w.lock(p.Name) {
		return struct{}{}, errBusy
	}
	defer w.unlock(p.Name)

	// Stop by project name, so this works even if the checkout is broken.
	// Without -v, named volumes and their data stay.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := runQuiet(rootCmd(ctx, "/", "docker", "compose", "-p", p.Name, "down", "--remove-orphans")); err != nil {
		return struct{}{}, fmt.Errorf("could not stop the app, so nothing was removed: %w", err)
	}
	// Take the site away, then its certificate: Certbot would otherwise keep
	// trying to renew it for a hostname that no longer answers.
	if out, err := nginx.Remove(ctx, nginx.SitePath(name)); err != nil {
		return struct{}{}, fmt.Errorf("%w: %s", err, out)
	}
	if host, err := ids.ParseHostname(p.Hostname); err == nil && exists(nginx.CertPath(host)) {
		if err := runQuiet(rootCmd(ctx, "/", "certbot", "delete", "--non-interactive", "--cert-name", host.String())); err != nil {
			return struct{}{}, err
		}
	}
	_, lookupErr := user.Lookup(name.DeployUser())
	if err := removeUserAndDir(name, p.Dir, lookupErr == nil, true); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, w.db.DeleteProject(p.Name)
}

func (w *Worker) env(ctx context.Context, req api.EnvRequest) (api.EnvResponse, error) {
	var none api.EnvResponse
	p, _, err := w.project(req.Name)
	if err != nil {
		return none, err
	}
	checkName := func(n string) error {
		if err := envfile.CheckName(n); err != nil {
			return userError{err.Error()}
		}
		if envfile.Reserved(n) {
			return userErr("%s is set by Berth and cannot be changed", n)
		}
		return nil
	}
	for n, v := range req.Set {
		if err := checkName(n); err != nil {
			return none, err
		}
		if err := envfile.CheckValue(v); err != nil {
			return none, userErr("%s: %v", n, err)
		}
	}
	for _, n := range append(append([]string{}, req.Generate...), req.Unset...) {
		if err := checkName(n); err != nil {
			return none, err
		}
	}

	if !w.lock(p.Name) {
		return none, errBusy
	}
	defer w.unlock(p.Name)

	vars, err := readEnv(p.Dir)
	if err != nil {
		return none, err
	}
	if len(req.Set)+len(req.Generate)+len(req.Unset) > 0 {
		for n, v := range req.Set {
			vars[n] = v
		}
		for _, n := range req.Generate {
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				return none, err
			}
			vars[n] = base64.RawURLEncoding.EncodeToString(secret)
		}
		for _, n := range req.Unset {
			delete(vars, n)
		}
		if err := writeEnv(p.Dir, vars); err != nil {
			return none, err
		}
	}
	set, missing, err := envNames(p.Dir, vars)
	return api.EnvResponse{Set: set, Missing: missing}, err
}

// envNames lists which names have a value and which names from .env.example
// still need one. Never the values.
func envNames(projectDir string, vars map[string]string) (set, missing []string, err error) {
	set = []string{}
	for _, n := range envfile.Names(vars) {
		if !envfile.Reserved(n) {
			set = append(set, n)
		}
	}
	example, err := readRepoFile(projectDir, ".env.example")
	if err != nil {
		return set, []string{}, err
	}
	missing = envfile.Missing(example, vars)
	if missing == nil {
		missing = []string{}
	}
	return set, missing, nil
}

func (w *Worker) status(ctx context.Context, req api.NameRequest) (api.StatusResponse, error) {
	var none api.StatusResponse
	p, _, err := w.project(req.Name)
	if err != nil {
		return none, err
	}
	resp := api.StatusResponse{
		Name: p.Name, Repo: p.Repo, Hostname: p.Hostname, Port: p.Port,
		PublicKey: p.PublicKey, LiveCommit: p.LiveCommit,
	}
	if host, err := ids.ParseHostname(p.Hostname); err == nil {
		if name, err := ids.ParseName(p.Name); err == nil {
			resp.SiteLive = exists(nginx.SitePath(name)) && exists(nginx.CertPath(host))
		}
	}
	d, err := w.db.LastDeploy(p.Name)
	// Status is polled during a deploy. Asking the app each time would fill
	// its log with requests while it is being replaced anyway.
	if err == nil && d.Status == state.Running {
		resp.Health = api.HealthDeploying
	} else {
		resp.Health = health(ctx, p)
	}
	if err == nil {
		info := &api.DeployInfo{
			ID: d.ID, Status: d.Status, Step: d.Step, Commit: d.Commit, Error: d.Error,
			Missing: d.Missing, StartedAt: d.StartedAt, FinishedAt: d.FinishedAt,
		}
		if d.Status == state.Failed {
			info.Log = lastLines(d.Log, 40)
		}
		resp.Deploy = info
	} else if !errors.Is(err, state.ErrNotFound) {
		return none, err
	}
	vars, err := readEnv(p.Dir)
	if err != nil {
		return none, err
	}
	resp.EnvSet, resp.EnvMissing, err = envNames(p.Dir, vars)
	return resp, err
}

func health(ctx context.Context, p state.Project) string {
	switch {
	case p.LiveCommit == "":
		return api.HealthNotDeployed
	case probe(ctx, p.Port):
		return api.HealthUp
	default:
		return api.HealthDown
	}
}

func (w *Worker) list(ctx context.Context, _ struct{}) (api.ListResponse, error) {
	projects, err := w.db.Projects()
	if err != nil {
		return api.ListResponse{}, err
	}
	out := make([]api.ProjectSummary, len(projects))
	var wg sync.WaitGroup
	for i, p := range projects {
		out[i] = api.ProjectSummary{Name: p.Name, Hostname: p.Hostname, Port: p.Port, LiveCommit: p.LiveCommit}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].Health = health(ctx, p)
		}()
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	domains, err := w.db.Domains()
	return api.ListResponse{Projects: out, Domains: domains}, err
}

func (w *Worker) logs(ctx context.Context, req api.NameRequest) (api.LogsResponse, error) {
	var none api.LogsResponse
	p, _, err := w.project(req.Name)
	if err != nil {
		return none, err
	}
	// Without the values there is nothing to mask with, so fail first.
	vars, err := readEnv(p.Dir)
	if err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := &tail{max: 1 << 20}
	if err := run(rootCmd(ctx, "/", "docker", "compose", "-p", p.Name, "logs", "--no-color", "--tail", "200"), out); err != nil {
		return none, err
	}
	return api.LogsResponse{Lines: lastLines(envfile.NewMasker(vars).Mask(out.String()), 200)}, nil
}
