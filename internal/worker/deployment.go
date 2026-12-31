//go:build linux

package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// hasCert tells whether Certbot holds a certificate for a hostname. Tests
// change it.
var hasCert = func(host ids.Hostname) bool { return exists(nginx.CertPath(host)) }

// create adds a deployment: a folder, a deploy key, a port and an empty
// checkout. Nothing is fetched yet, because the key must be added to GitHub
// first.
//
// Sent again for a deployment that has not been deployed yet, it returns
// that deployment and can still change its branch. That is how an
// interrupted first deploy is continued.
//
// Berth runs what the repo's compose.yml says as root, so an agent may only
// name repos of the owners that root has allowed. Without that, a key for
// the MCP server would be worth root: its holder could deploy a repo of
// their own.
func (w *Worker) create(ctx context.Context, req api.CreateRequest) (api.Deployment, error) {
	var none api.Deployment
	repo, err := ids.ParseRepo(req.Repo)
	if err != nil {
		return none, userError{err.Error()}
	}
	if !isAdmin(ctx) {
		allowed := w.store.AllowedOwners()
		if !slices.ContainsFunc(allowed, func(o string) bool { return strings.EqualFold(o, repo.Owner()) }) {
			const how = `Someone with sudo on the server sets the list with: sudo berth config set allowed_owners <owner,owner>`
			if len(allowed) == 0 {
				return none, userErr("an agent may not add deployments yet, because no GitHub owner is allowed. %s", how)
			}
			return none, userErr("an agent may only add deployments of repos owned by %s, and %q is not one of them. %s",
				strings.Join(allowed, ", "), repo.Owner(), how)
		}
	}
	host, err := ids.ParseHostname(req.Hostname)
	if err != nil {
		return none, userError{err.Error()}
	}
	branchName := req.Branch
	if branchName == "" {
		branchName = "main"
	}
	branch, err := ids.ParseBranch(branchName)
	if err != nil {
		return none, userError{err.Error()}
	}

	w.admin.Lock()
	defer w.admin.Unlock()

	if existing, err := w.load(host); err == nil {
		if existing.repo != repo {
			return none, userErr("%s is already the URL of a deployment of %s", host, existing.repo)
		}
		if existing.LiveCommit != "" {
			return none, userErr("%s is already deployed, from the branch %q. To update it, deploy that URL; a new deployment needs a URL of its own",
				host, existing.branch)
		}
		if req.Branch != "" && existing.branch != branch {
			if !w.lock(host.String()) {
				return none, errBusy
			}
			err := w.store.SetBranch(host.String(), branch)
			w.unlock(host.String())
			if err != nil {
				return none, err
			}
			if existing, err = w.load(host); err != nil {
				return none, err
			}
		}
		return w.info(ctx, existing, false), nil
	} else if !errors.Is(err, state.ErrNotFound) {
		return none, err
	}

	if err := freeHostname(w.store.Deployments(), host); err != nil {
		return none, err
	}
	dir := filepath.Join(w.projectsDir, host.String())
	if exists(dir) {
		return none, userErr("%s already exists, but Berth has no deployment for it; move it away first", dir)
	}
	// Berth would serve the new app with that certificate, and delete it
	// when the deployment is removed.
	if hasCert(host) {
		return none, userErr("this server already has a certificate for %s, but Berth has no deployment for it. "+
			"If another site uses the URL, remove its nginx config first, then the certificate with: sudo certbot delete --cert-name %s", host, host)
	}
	u, err := lookupGitUser()
	if err != nil {
		return none, err
	}

	// From here on, a failure undoes what was created.
	done, saved := false, false
	defer func() {
		if !done {
			if saved {
				w.store.Delete(host.String())
			}
			os.RemoveAll(dir)
		}
	}()

	// The folder belongs to root, so berth-git can enter it but cannot
	// replace the checkout or touch the files root keeps beside it.
	if err := os.Mkdir(dir, 0o750); err != nil {
		return none, err
	}
	if err := errors.Join(os.Chown(dir, 0, int(u.gid)), os.Chmod(dir, 0o750)); err != nil {
		return none, err
	}
	if err := os.Mkdir(repoDir(dir), 0o755); err != nil {
		return none, err
	}
	if err := errors.Join(os.Chown(repoDir(dir), int(u.uid), int(u.gid)), os.Chmod(repoDir(dir), 0o755)); err != nil {
		return none, err
	}
	key := keyPath(dir)
	if err := runQuiet(rootCmd(ctx, dir, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "berth-"+host.String(), "-f", key)); err != nil {
		return none, err
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		return none, err
	}
	for _, f := range []string{key, key + ".pub"} {
		if err := os.Chown(f, int(u.uid), int(u.gid)); err != nil {
			return none, err
		}
	}
	if err := runQuiet(gitCmd(ctx, u, dir, "init", "--quiet", "--initial-branch", "main")); err != nil {
		return none, err
	}
	if err := runQuiet(gitCmd(ctx, u, dir, "remote", "add", "origin", repo.SSH())); err != nil {
		return none, err
	}
	d, err := w.store.Create(host, repo, branch, dir, strings.TrimSpace(string(pub)))
	if err != nil {
		return none, err
	}
	saved = true
	if err := writeEnv(dir, map[string]string{
		envfile.AppPort:     strconv.Itoa(d.Port),
		envfile.ProjectName: d.Project,
	}); err != nil {
		return none, err
	}
	done = true

	created, err := w.load(host)
	if err != nil {
		return none, err
	}
	return w.info(ctx, created, false), nil
}

// info turns a deployment into what callers see. The deploy log is only
// included on request, and only for a failed deploy.
func (w *Worker) info(ctx context.Context, d deployment, withLog bool) api.Deployment {
	out := api.Deployment{
		Hostname: d.Hostname, Repo: d.Repo, Branch: d.Branch, Port: d.Port,
		PublicKey: d.PublicKey, KeysURL: d.repo.KeysURL(), LiveCommit: d.LiveCommit,
		SiteLive:     exists(nginx.SitePath(d.host)) && exists(nginx.CertPath(d.host)),
		RemoteDeploy: hasDeployKey(w.deployKeysPath, d.host.String()),
		Redirects:    d.Redirects,
	}
	if dp := d.Deploy; dp != nil {
		out.Deploy = &api.DeployInfo{
			ID: dp.ID, Status: dp.Status, Step: dp.Step, Commit: dp.Commit, Error: dp.Error,
			Missing: dp.Missing, StartedAt: dp.StartedAt, FinishedAt: dp.FinishedAt,
		}
		if withLog && dp.Status == api.DeployFailed {
			out.Deploy.Log = lastLines(dp.Log, 40)
		}
	}
	// Status is polled during a deploy. Asking the app each time would fill
	// its log with requests while it is being replaced anyway.
	switch {
	case d.Deploy != nil && d.Deploy.Status == api.DeployRunning:
		out.Health = api.HealthDeploying
	case d.LiveCommit == "":
		out.Health = api.HealthNotDeployed
	case probe(ctx, d.Port):
		out.Health = api.HealthUp
	default:
		out.Health = api.HealthDown
	}
	return out
}

// access tests that the deploy key works and the branch exists, without
// fetching anything.
func (w *Worker) access(ctx context.Context, req api.Target) (api.AccessResponse, error) {
	d, err := w.deployment(req.Hostname)
	if err != nil {
		return api.AccessResponse{}, err
	}
	return checkAccess(ctx, d, io.Discard)
}

// checkAccess asks GitHub for the branch. What git and ssh print goes to
// log; it holds no secrets.
func checkAccess(ctx context.Context, d deployment, log io.Writer) (api.AccessResponse, error) {
	u, err := lookupGitUser()
	if err != nil {
		return api.AccessResponse{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var out bytes.Buffer
	err = run(gitCmd(ctx, u, d.Dir, "ls-remote", "--exit-code", "origin", d.branch.Ref()), io.MultiWriter(&out, log))
	if err == nil {
		return api.AccessResponse{OK: true}, nil
	}
	code := -1
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	resp := api.AccessResponse{Problem: accessProblem(code, out.String())}
	switch resp.Problem {
	case api.ProblemBranch:
		resp.Message = fmt.Sprintf("the repo %s has no branch named %q", d.repo, d.branch)
	case api.ProblemKey:
		resp.Message = fmt.Sprintf("GitHub did not let this server read %s. Check that the deploy key is added at %s and that the repo name is right", d.repo, d.repo.KeysURL())
	default:
		resp.Message = fmt.Sprintf("this server could not reach %s on GitHub, and the deploy key was not the reason: %s", d.repo, lastLine(out.String()))
	}
	return resp, nil
}

// accessProblem tells why "git ls-remote --exit-code" failed. Git ends with
// 2 if it reached the repo but found no such branch. GitHub answers a key it
// does not know with "Permission denied", and a key of another repo with
// "Repository not found". Anything else never got as far as the key: no
// network, GitHub down, or a host key that is not the pinned one.
func accessProblem(exitCode int, output string) string {
	switch {
	case exitCode == 2:
		return api.ProblemBranch
	case strings.Contains(output, "Permission denied") || strings.Contains(output, "Repository not found"):
		return api.ProblemKey
	}
	return api.ProblemUnreachable
}

// lastLine returns the last line of command output that says something,
// which for git and ssh is the cause.
func lastLine(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "fatal: Could not read from remote repository") &&
			!strings.HasPrefix(l, "Please make sure") && !strings.HasPrefix(l, "and the repository exists") {
			return l
		}
	}
	return "git gave no reason"
}

func (w *Worker) env(ctx context.Context, req api.EnvRequest) (api.EnvResponse, error) {
	var none api.EnvResponse
	d, err := w.deployment(req.Hostname)
	if err != nil {
		return none, err
	}
	names := slices.Concat(envfile.Names(req.Set), req.Generate, req.Unset)
	for _, n := range names {
		if err := envfile.CheckName(n); err != nil {
			return none, userError{err.Error()}
		}
		if envfile.Reserved(n) {
			return none, userErr("%s is set by Berth and cannot be changed", n)
		}
	}
	for n, v := range req.Set {
		if err := envfile.CheckValue(v); err != nil {
			return none, userErr("%s: %v", n, err)
		}
	}
	// Every name in .env reaches the app, and Compose reads the file too.
	// Some names are instructions, such as NODE_OPTIONS or COMPOSE_PROFILES,
	// so an agent may change only the names the repo itself asks for.
	if !isAdmin(ctx) && len(names) > 0 {
		example, err := readRepoFile(d.Dir, ".env.example")
		if err != nil {
			return none, err
		}
		if example == nil {
			return none, userErr("an agent may only change the names listed in the repo's .env.example, and the server has no copy of it yet. " +
				"Call deploy first: it fetches the code and stops with the names that need a value")
		}
		listed := envfile.ExampleNames(example)
		for _, n := range names {
			if !slices.Contains(listed, n) {
				return none, userErr("%s is not listed in the repo's .env.example, and an agent may only change the names listed there. "+
					"Add it to .env.example, push and deploy; or someone sets it on the server with: sudo berth env %s %s", n, d.Hostname, n)
			}
		}
	}

	if !w.lock(d.Hostname) {
		return none, errBusy
	}
	defer w.unlock(d.Hostname)

	vars, err := readEnv(d.Dir)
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
		if err := writeEnv(d.Dir, vars); err != nil {
			return none, err
		}
	}
	set, missing, err := envNames(d.Dir, vars)
	return api.EnvResponse{Set: set, Missing: missing}, err
}

// envNames lists which names have a value and which names from .env.example
// still need one. Never the values.
func envNames(deploymentDir string, vars map[string]string) (set, missing []string, err error) {
	set = []string{}
	for _, n := range envfile.Names(vars) {
		if !envfile.Reserved(n) {
			set = append(set, n)
		}
	}
	example, err := readRepoFile(deploymentDir, ".env.example")
	if err != nil {
		return set, []string{}, err
	}
	missing = envfile.Missing(example, vars)
	if missing == nil {
		missing = []string{}
	}
	return set, missing, nil
}

func (w *Worker) status(ctx context.Context, req api.Target) (api.StatusResponse, error) {
	var none api.StatusResponse
	d, err := w.deployment(req.Hostname)
	if err != nil {
		return none, err
	}
	vars, err := readEnv(d.Dir)
	if err != nil {
		return none, err
	}
	resp := api.StatusResponse{Deployment: w.info(ctx, d, true)}
	resp.EnvSet, resp.EnvMissing, err = envNames(d.Dir, vars)
	return resp, err
}

func (w *Worker) list(ctx context.Context, _ struct{}) (api.ListResponse, error) {
	saved := w.store.Deployments()
	out := make([]api.Deployment, len(saved))
	var wg sync.WaitGroup
	for i, s := range saved {
		d, err := w.deployment(s.Hostname)
		if err != nil {
			return api.ListResponse{}, err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = w.info(ctx, d, false)
		}()
	}
	wg.Wait()
	return api.ListResponse{Deployments: out, DefaultDomain: w.store.DefaultDomain()}, nil
}

func (w *Worker) logs(ctx context.Context, req api.Target) (api.LogsResponse, error) {
	var none api.LogsResponse
	d, err := w.deployment(req.Hostname)
	if err != nil {
		return none, err
	}
	// Without the values there is nothing to mask with, so fail first.
	masker, err := logMasker(d.Dir)
	if err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := &tail{max: 1 << 20}
	if err := run(rootCmd(ctx, "/", "docker", "compose", "-p", d.project.String(), "logs", "--no-color", "--tail", "200"), out); err != nil {
		return none, err
	}
	return api.LogsResponse{Lines: lastLines(masker.Mask(out.String()), 200)}, nil
}

var volumeRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// remove deletes everything that belongs to a deployment: containers,
// images, volumes with their data, the site and its certificate, the
// checkout, .env and the deploy key. The command line warns and asks first.
func (w *Worker) remove(ctx context.Context, req api.Target) (struct{}, error) {
	w.admin.Lock()
	defer w.admin.Unlock()
	d, err := w.deployment(req.Hostname)
	if err != nil {
		return struct{}{}, err
	}
	if !w.lock(d.Hostname) {
		return struct{}{}, errBusy
	}
	defer w.unlock(d.Hostname)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	// First, so that a key can never outlive its deployment and deploy a
	// later one at the same URL.
	if err := dropDeployKeys(w.deployKeysPath, d.host.String()); err != nil {
		return struct{}{}, fmt.Errorf("could not remove the remote-deploy keys, so nothing was removed: %w", err)
	}
	// By project name, so this works even if the checkout is broken.
	project := d.project.String()
	if err := runQuiet(rootCmd(ctx, "/", "docker", "compose", "-p", project, "down", "--remove-orphans", "--rmi", "local")); err != nil {
		return struct{}{}, fmt.Errorf("could not stop the app, so nothing was removed: %w", err)
	}
	// Compose labels the volumes it creates with the project name.
	list := rootCmd(ctx, "/", "docker", "volume", "ls", "--quiet", "--filter", "label=com.docker.compose.project="+project)
	var volumes bytes.Buffer
	list.Stdout = &volumes
	if err := list.Run(); err != nil {
		return struct{}{}, fmt.Errorf("docker volume ls: %w", err)
	}
	for _, v := range strings.Fields(volumes.String()) {
		if !volumeRE.MatchString(v) {
			return struct{}{}, errors.New("docker listed a volume with an unexpected name")
		}
		if err := runQuiet(rootCmd(ctx, "/", "docker", "volume", "rm", v)); err != nil {
			return struct{}{}, err
		}
	}
	// The site, then its certificate: Certbot would otherwise keep trying to
	// renew it for a hostname that no longer answers.
	if out, err := nginx.Remove(ctx, nginx.SitePath(d.host)); err != nil {
		return struct{}{}, fmt.Errorf("%w: %s", err, out)
	}
	if exists(nginx.CertPath(d.host)) {
		certbotMu.Lock()
		err := runQuiet(rootCmd(ctx, "/", "certbot", "delete", "--non-interactive", "--cert-name", d.host.String()))
		certbotMu.Unlock()
		if err != nil {
			return struct{}{}, err
		}
	}
	// The folder is named after the validated hostname, so this cannot reach
	// anything else.
	if filepath.Base(d.Dir) != d.host.String() || !filepath.IsAbs(d.Dir) || filepath.Dir(d.Dir) == "/" {
		return struct{}{}, fmt.Errorf("refusing to delete unexpected path %q", d.Dir)
	}
	if err := os.RemoveAll(d.Dir); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, w.store.Delete(d.Hostname)
}

// config returns the settings, after changing one if asked to.
func (w *Worker) config(ctx context.Context, req api.ConfigRequest) (api.ConfigResponse, error) {
	var none api.ConfigResponse
	switch req.Key {
	case "":
	case "default_domain":
		domain := ""
		if req.Value != "" {
			host, err := ids.ParseHostname(req.Value)
			if err != nil {
				return none, userErr(`default_domain must be a domain such as "example.com", or empty`)
			}
			domain = host.String()
		}
		if err := w.store.SetDefaultDomain(domain); err != nil {
			return none, err
		}
	case "allowed_owners":
		owners := []string{}
		for _, o := range strings.Split(req.Value, ",") {
			o = strings.TrimSpace(o)
			if o == "" || slices.ContainsFunc(owners, func(have string) bool { return strings.EqualFold(have, o) }) {
				continue
			}
			if !ids.ValidOwner(o) {
				return none, userErr(`allowed_owners must be GitHub users or organizations separated by commas, such as "you,your-org"; %q is not one`, o)
			}
			owners = append(owners, o)
		}
		if err := w.store.SetAllowedOwners(owners); err != nil {
			return none, err
		}
	default:
		return none, userErr("unknown setting %q; the settings are default_domain and allowed_owners", req.Key)
	}
	return api.ConfigResponse{DefaultDomain: w.store.DefaultDomain(), AllowedOwners: w.store.AllowedOwners()}, nil
}
