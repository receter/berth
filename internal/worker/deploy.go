//go:build linux

package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/checks"
	"github.com/receter/berth/internal/envfile"
)

const (
	deployTimeout = 45 * time.Minute
	healthTimeout = 60 * time.Second
)

// deploy starts a deploy and returns straight away. Callers follow it with
// status.
func (w *Worker) deploy(ctx context.Context, req api.Target) (api.DeployResponse, error) {
	var none api.DeployResponse
	dep, err := w.deployment(req.Hostname)
	if err != nil {
		return none, err
	}
	if !w.lock(dep.Hostname) {
		return none, errBusy
	}
	id, err := w.store.StartDeploy(dep.Hostname, api.StepFetch)
	if err != nil {
		w.unlock(dep.Hostname)
		return none, err
	}
	w.deploys.Add(1)
	go func() {
		defer w.deploys.Done()
		ctx, cancel := context.WithTimeout(w.ctx, deployTimeout)
		defer cancel()
		d := &deployRun{w: w, dep: dep, id: id, log: &tail{max: 256 << 10}}
		missing, err := d.run(ctx)
		d.finish(ctx, missing, err)
	}()
	return api.DeployResponse{DeployID: id}, nil
}

type deployRun struct {
	w      *Worker
	dep    deployment
	id     int64
	log    *tail
	masker *envfile.Masker // nil until .env has been read
}

func (d *deployRun) step(name string) {
	fmt.Fprintf(d.log, "\n== %s ==\n", name)
	if err := d.w.store.SetDeployStep(d.dep.Hostname, name); err != nil {
		log.Printf("deploy %d: %v", d.id, err)
	}
}

// finish saves the result and frees the deployment. Everything that leaves
// here is masked.
func (d *deployRun) finish(ctx context.Context, missing []string, err error) {
	status, result, errText := api.DeploySucceeded, "ok", ""
	if err != nil {
		status, result, errText = api.DeployFailed, "failed", d.masker.Mask(err.Error())
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			errText = "the deploy took longer than " + deployTimeout.String() + " and was stopped"
		case ctx.Err() != nil:
			errText = "interrupted: the worker stopped during this deploy"
		}
	}
	log.Printf("deploy %d of %s: %s %s", d.id, d.dep.Hostname, result, strings.ReplaceAll(errText, "\n", " | "))
	if auditErr := d.w.store.Audit("worker", "deploy-result", d.dep.Hostname, result, errText); auditErr != nil {
		log.Printf("could not write the audit log: %v", auditErr)
	}
	// Last, so the deployment is free again as soon as callers see the result.
	text := lastLines(d.masker.Mask(d.log.String()), 200)
	if saveErr := d.w.store.FinishDeploy(d.dep.Hostname, status, errText, missing, text); saveErr != nil {
		log.Printf("deploy %d: could not save the result: %v", d.id, saveErr)
	}
	d.w.unlock(d.dep.Hostname)
}

// run carries out the deploy. If it stops because .env values are missing,
// it returns their names.
func (d *deployRun) run(ctx context.Context) (missing []string, err error) {
	dep := d.dep
	u, err := lookupGitUser()
	if err != nil {
		return nil, err
	}
	vars, err := readEnv(dep.Dir)
	if err != nil {
		return nil, err
	}
	// The log of a failed health check quotes the app, which may still be
	// the old version, so this masks the old values too.
	if d.masker, err = logMasker(dep.Dir); err != nil {
		return nil, err
	}

	// 1. Fetch the deployment's branch as berth-git. Testing the key and the
	// branch first gives a clear answer about which of the two is wrong.
	d.step(api.StepFetch)
	if access, err := checkAccess(ctx, dep, d.log); err != nil {
		return nil, err
	} else if !access.OK {
		return nil, errors.New(access.Message)
	}
	if err := run(d.git(ctx, u, "-c", "gc.autoDetach=false", "fetch", "--depth", "1", "--no-tags", "origin", dep.branch.Ref()), d.log); err != nil {
		return nil, fmt.Errorf("could not fetch the branch %q of %s (see the log)", dep.branch, dep.repo)
	}
	// A committed .env would replace the server's own on checkout, so look
	// before checking out.
	tracked, err := d.gitOutput(ctx, u, "ls-tree", "--name-only", "FETCH_HEAD", "--", ".env")
	if err != nil {
		return nil, err
	}
	if tracked != "" {
		return nil, errors.New(".env is committed to git; remove it with \"git rm --cached .env\", add it to .gitignore and change any secrets it held")
	}
	// No local branch: its name would have to be made up, and "git status"
	// in the checkout would then show a branch the deployment may not track.
	if err := run(d.git(ctx, u, "checkout", "--quiet", "--force", "--detach", "FETCH_HEAD"), d.log); err != nil {
		return nil, err
	}
	commit, err := d.gitOutput(ctx, u, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(d.log, "commit %s\n", commit)
	if err := d.w.store.SetDeployCommit(dep.Hostname, commit); err != nil {
		return nil, err
	}

	// 2. Write the port and project name to .env, then run the repo checks.
	d.step(api.StepCheck)
	vars[envfile.AppPort] = strconv.Itoa(dep.Port)
	vars[envfile.ProjectName] = dep.project.String()
	if err := writeEnv(dep.Dir, vars); err != nil {
		return nil, err
	}
	example, err := readRepoFile(dep.Dir, ".env.example")
	if err != nil {
		return nil, err
	}
	if missing := envfile.Missing(example, vars); len(missing) > 0 {
		return missing, fmt.Errorf("these names from .env.example have no value yet: %s", strings.Join(missing, ", "))
	}
	if composeFile, err := readRepoFile(dep.Dir, "compose.yml"); err != nil {
		return nil, err
	} else if composeFile == nil {
		return nil, errors.New("the repo has no compose.yml. \"berth guide\", or the get_guide tool, explains how to package a project")
	}
	problems, err := d.repoProblems(ctx)
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return nil, errors.New("the repo breaks these rules:\n- " + strings.Join(problems, "\n- "))
	}

	// 3. Build. If this fails, the old version keeps running.
	d.step(api.StepBuild)
	if err := run(d.compose(ctx, "build"), d.log); err != nil {
		if dep.LiveCommit == "" {
			return nil, errors.New("the build failed (see the log)")
		}
		return nil, errors.New("the build failed; the previous version keeps running")
	}

	// 4. Start the new version.
	d.step(api.StepStart)
	if err := run(d.compose(ctx, "up", "--detach", "--remove-orphans"), d.log); err != nil {
		return nil, errors.New("docker compose up failed; check the app with \"berth status\" and \"berth logs\"")
	}
	// Remember what the containers were started with, for masking logs.
	if err := writeEnvFile(dep.Dir, deployedEnvPath, vars); err != nil {
		return nil, err
	}
	if err := d.w.store.SetLiveCommit(dep.Hostname, commit); err != nil {
		return nil, err
	}

	// 5. Wait for the app to answer.
	d.step(api.StepHealth)
	if err := d.waitHealthy(ctx); err != nil {
		fmt.Fprintf(d.log, "\n-- last app output --\n")
		logs, cancel := context.WithTimeout(ctx, 20*time.Second)
		run(rootCmd(logs, "/", "docker", "compose", "-p", dep.project.String(), "logs", "--no-color", "--tail", "40"), d.log)
		cancel()
		return nil, err
	}

	// 6. Set up the site if it is not live yet. On later deploys this only
	// rewrites the nginx config if Berth's template has changed.
	d.step(api.StepSite)
	if err := d.setupSite(ctx); err != nil {
		return nil, err
	}

	// 7. Clean up dangling images and build cache older than 7 days. A
	// failure here does not fail the deploy.
	d.step(api.StepCleanup)
	for _, args := range [][]string{
		{"image", "prune", "--force", "--filter", "until=168h"},
		{"builder", "prune", "--force", "--filter", "until=168h"},
	} {
		if err := run(rootCmd(ctx, "/", "docker", args...), d.log); err != nil {
			fmt.Fprintf(d.log, "cleanup: %v\n", err)
		}
	}
	return nil, nil
}

func (d *deployRun) git(ctx context.Context, u gitUser, args ...string) *exec.Cmd {
	return gitCmd(ctx, u, d.dep.Dir, args...)
}

// gitOutput returns the trimmed standard output of a git command.
func (d *deployRun) gitOutput(ctx context.Context, u gitUser, args ...string) (string, error) {
	cmd := d.git(ctx, u, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, d.log
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", commandName(cmd), err)
	}
	return strings.TrimSpace(out.String()), nil
}

// compose prepares a Compose command for this deployment. The project name
// and file are fixed, so neither a "name:" in the file nor an override file
// can change them.
func (d *deployRun) compose(ctx context.Context, args ...string) *exec.Cmd {
	full := append([]string{"compose", "--progress", "plain", "--ansi", "never", "-p", d.dep.project.String(), "-f", "compose.yml"}, args...)
	return rootCmd(ctx, repoDir(d.dep.Dir), "docker", full...)
}

// repoProblems resolves the Compose file and runs the repo rules on it.
func (d *deployRun) repoProblems(ctx context.Context) ([]string, error) {
	// The resolved config contains every secret. It stays in memory, goes
	// to the checks and nowhere else. Its error messages can quote resolved
	// values too, so they are dropped.
	cmd := d.compose(ctx, "config", "--format", "json")
	var config bytes.Buffer
	cmd.Stdout = &config
	if err := cmd.Run(); err != nil {
		// With --quiet, Compose prints what is wrong and not the config.
		return nil, fmt.Errorf("docker compose could not read compose.yml. Run \"berth check .\" in the repo on your dev machine to see why. "+
			"If it passes there, run \"sudo docker compose config --quiet\" in %s on the server", repoDir(d.dep.Dir))
	}
	dockerignore, err := readRepoFile(d.dep.Dir, ".dockerignore")
	if err != nil {
		return nil, err
	}
	// EnvTracked stays false: run already refused a committed .env.
	return checks.Repo{ComposeConfig: config.Bytes(), AppPort: d.dep.Port, Dockerignore: dockerignore}.Problems()
}

func (d *deployRun) waitHealthy(ctx context.Context) error {
	deadline := time.Now().Add(healthTimeout)
	for {
		if probe(ctx, d.dep.Port) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the app did not answer on http://127.0.0.1:%d/ within %s; the new version stays in place",
				d.dep.Port, healthTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
