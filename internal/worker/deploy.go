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
	"github.com/receter/berth/internal/ids"
	"github.com/receter/berth/internal/state"
)

const (
	deployTimeout = 45 * time.Minute
	healthTimeout = 60 * time.Second
)

// deploy starts a deploy and returns straight away. Callers follow it with
// status.
func (w *Worker) deploy(ctx context.Context, req api.NameRequest) (api.DeployResponse, error) {
	var none api.DeployResponse
	p, name, err := w.project(req.Name)
	if err != nil {
		return none, err
	}
	if !w.lock(p.Name) {
		return none, errBusy
	}
	id, err := w.db.StartDeploy(p.Name, api.StepFetch)
	if err != nil {
		w.unlock(p.Name)
		return none, err
	}
	w.deploys.Add(1)
	go func() {
		defer w.deploys.Done()
		ctx, cancel := context.WithTimeout(w.ctx, deployTimeout)
		defer cancel()
		d := &deployRun{w: w, p: p, name: name, id: id, log: &tail{max: 256 << 10}}
		missing, err := d.run(ctx)
		d.finish(ctx, missing, err)
	}()
	return api.DeployResponse{DeployID: id}, nil
}

type deployRun struct {
	w      *Worker
	p      state.Project
	name   ids.Name
	id     int64
	log    *tail
	masker *envfile.Masker // nil until .env has been read
}

func (d *deployRun) step(name string) {
	fmt.Fprintf(d.log, "\n== %s ==\n", name)
	if err := d.w.db.SetDeployStep(d.id, name); err != nil {
		log.Printf("deploy %d: %v", d.id, err)
	}
}

// finish saves the result and frees the project. Everything that leaves
// here is masked.
func (d *deployRun) finish(ctx context.Context, missing []string, err error) {
	status, errText := state.Succeeded, ""
	if err != nil {
		status, errText = state.Failed, d.masker.Mask(err.Error())
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			errText = "the deploy took longer than " + deployTimeout.String() + " and was stopped"
		case ctx.Err() != nil:
			errText = "interrupted: the worker stopped during this deploy"
		}
	}
	result := "ok"
	if err != nil {
		result = "failed"
	}
	log.Printf("deploy %d of %s: %s %s", d.id, d.p.Name, result, strings.ReplaceAll(errText, "\n", " | "))
	if dbErr := d.w.db.Audit("worker", "deploy-result", d.p.Name, result, errText); dbErr != nil {
		log.Printf("could not write the audit log: %v", dbErr)
	}
	// Last, so the project is free again as soon as callers see the result.
	if dbErr := d.w.db.FinishDeploy(d.id, status, errText, missing, d.masker.Mask(d.log.String())); dbErr != nil {
		log.Printf("deploy %d: could not save the result: %v", d.id, dbErr)
	}
	d.w.unlock(d.p.Name)
}

// run carries out the deploy. If it stops because .env values are missing,
// it returns their names.
func (d *deployRun) run(ctx context.Context) (missing []string, err error) {
	p := d.p
	u, err := lookupDeployUser(d.name)
	if err != nil {
		return nil, err
	}
	vars, err := readEnv(p.Dir)
	if err != nil {
		return nil, err
	}
	// The log of a failed health check quotes the app, which may still be
	// the old version, so this masks the old values too.
	if d.masker, err = logMasker(p.Dir); err != nil {
		return nil, err
	}

	// 1. Fetch the main branch as the deploy user.
	d.step(api.StepFetch)
	if err := run(d.git(ctx, u, "-c", "gc.autoDetach=false", "fetch", "--depth", "1", "--no-tags", "origin", "refs/heads/main"), d.log); err != nil {
		return nil, fmt.Errorf("could not fetch the main branch of %s; check that the deploy key is added to the repo and that the branch exists", p.Repo)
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
	if err := run(d.git(ctx, u, "checkout", "--quiet", "--force", "-B", "main", "FETCH_HEAD"), d.log); err != nil {
		return nil, err
	}
	commit, err := d.gitOutput(ctx, u, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(d.log, "commit %s\n", commit)
	if err := d.w.db.SetDeployCommit(d.id, commit); err != nil {
		return nil, err
	}

	// 2. Write the port and project name to .env, then run the repo checks.
	d.step(api.StepCheck)
	vars[envfile.AppPort] = strconv.Itoa(p.Port)
	vars[envfile.ProjectName] = p.Name
	if err := writeEnv(p.Dir, vars); err != nil {
		return nil, err
	}
	example, err := readRepoFile(p.Dir, ".env.example")
	if err != nil {
		return nil, err
	}
	if missing := envfile.Missing(example, vars); len(missing) > 0 {
		return missing, fmt.Errorf("these names from .env.example have no value yet: %s", strings.Join(missing, ", "))
	}
	if composeFile, err := readRepoFile(p.Dir, "compose.yml"); err != nil {
		return nil, err
	} else if composeFile == nil {
		return nil, errors.New("the repo has no compose.yml")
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
		return nil, errors.New("the build failed; the previous version keeps running")
	}

	// 4. Start the new version.
	d.step(api.StepStart)
	if err := run(d.compose(ctx, "up", "--detach", "--remove-orphans"), d.log); err != nil {
		return nil, errors.New("docker compose up failed; check the app with \"berth status\" and \"berth logs\"")
	}
	// Remember what the containers were started with, for masking logs.
	if err := writeEnvFile(p.Dir, deployedEnvPath, vars); err != nil {
		return nil, err
	}
	if err := d.w.db.SetLiveCommit(p.Name, commit); err != nil {
		return nil, err
	}

	// 5. Wait for the app to answer.
	d.step(api.StepHealth)
	if err := d.waitHealthy(ctx); err != nil {
		fmt.Fprintf(d.log, "\n-- last app output --\n")
		logs, cancel := context.WithTimeout(ctx, 20*time.Second)
		run(rootCmd(logs, "/", "docker", "compose", "-p", p.Name, "logs", "--no-color", "--tail", "40"), d.log)
		cancel()
		return nil, err
	}

	// 6. Set up the site. On later deploys this only rewrites the nginx
	// config if Berth's template or the project's port has changed.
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

func (d *deployRun) git(ctx context.Context, u deployUser, args ...string) *exec.Cmd {
	return userCmd(ctx, u, d.p.Dir, repoDir(d.p.Dir), "git", args...)
}

// gitOutput returns the trimmed standard output of a git command.
func (d *deployRun) gitOutput(ctx context.Context, u deployUser, args ...string) (string, error) {
	cmd := d.git(ctx, u, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, d.log
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", commandName(cmd), err)
	}
	return strings.TrimSpace(out.String()), nil
}

// compose prepares a Compose command for this project. The project name and
// file are fixed, so neither a "name:" in the file nor an override file can
// change them.
func (d *deployRun) compose(ctx context.Context, args ...string) *exec.Cmd {
	full := append([]string{"compose", "--progress", "plain", "--ansi", "never", "-p", d.p.Name, "-f", "compose.yml"}, args...)
	return rootCmd(ctx, repoDir(d.p.Dir), "docker", full...)
}

// repoProblems resolves the Compose file and runs the repo rules on it.
func (d *deployRun) repoProblems(ctx context.Context) ([]string, error) {
	// The resolved config contains every secret. It stays in memory, goes
	// to the checks and nowhere else.
	// Its error messages can quote resolved values too, so they are dropped.
	cmd := d.compose(ctx, "config", "--format", "json")
	var config bytes.Buffer
	cmd.Stdout = &config
	if err := cmd.Run(); err != nil {
		return nil, errors.New("docker compose could not read compose.yml; run \"berth check .\" in the repo on your dev machine to see why")
	}
	dockerignore, err := readRepoFile(d.p.Dir, ".dockerignore")
	if err != nil {
		return nil, err
	}
	// EnvTracked stays false: run already refused a committed .env.
	return checks.Repo{ComposeConfig: config.Bytes(), AppPort: d.p.Port, Dockerignore: dockerignore}.Problems()
}

func (d *deployRun) waitHealthy(ctx context.Context) error {
	deadline := time.Now().Add(healthTimeout)
	for {
		if probe(ctx, d.p.Port) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the app did not answer on http://127.0.0.1:%d/ within %s; the new version stays in place",
				d.p.Port, healthTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
