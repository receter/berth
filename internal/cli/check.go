package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/receter/berth/internal/checks"
	"github.com/receter/berth/internal/envfile"
)

// cmdCheck runs the repo rules on a local checkout. It needs Docker Compose
// but not the worker, so it works on a dev machine. The server runs the same
// rules again on every deploy.
func cmdCheck(args []string) error {
	dir := "."
	switch len(args) {
	case 0:
	case 1:
		dir = args[0]
	default:
		return usageError("berth check [dir]")
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yml")); err != nil {
		return fmt.Errorf("there is no compose.yml in %s", dir)
	}

	// The same command as on the server, with a placeholder for APP_PORT.
	// The process environment takes priority over a local .env.
	cmd := exec.Command("docker", "compose", "-p", "berth-check", "-f", "compose.yml", "config", "--format", "json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), envfile.AppPort+"="+strconv.Itoa(checks.PlaceholderPort))
	var config, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &config, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("berth check needs Docker with the Compose plugin, and \"docker\" was not found")
		}
		hint := ""
		if _, statErr := os.Stat(filepath.Join(dir, ".env")); errors.Is(statErr, fs.ErrNotExist) {
			hint = "\nThere is no .env here. If compose.yml uses env_file, create one first, for example with \"cp .env.example .env\"."
		}
		return fmt.Errorf("docker compose could not read compose.yml:\n%s%s", strings.TrimSpace(stderr.String()), hint)
	}

	repo := checks.Repo{ComposeConfig: config.Bytes(), AppPort: checks.PlaceholderPort}
	dockerignore, err := os.ReadFile(filepath.Join(dir, ".dockerignore"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	repo.Dockerignore = dockerignore

	// "git ls-files --error-unmatch" succeeds only for a tracked file. Outside
	// a git repo it fails too, and then there is nothing to check.
	git := exec.Command("git", "ls-files", "--error-unmatch", "--", ".env")
	git.Dir = dir
	repo.EnvTracked = git.Run() == nil

	problems, err := repo.Problems()
	if err != nil {
		return err
	}
	if len(problems) == 0 {
		fmt.Println("All repo rules pass. The server also checks that every name in .env.example has a value.")
		return nil
	}
	fmt.Fprintf(os.Stderr, "This repo breaks %d repo rule(s):\n", len(problems))
	for _, p := range problems {
		fmt.Fprintf(os.Stderr, "- %s\n", p)
	}
	return errSilent{}
}
