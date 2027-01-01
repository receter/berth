package guides

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/receter/berth/internal/checks"
)

func TestStacks(t *testing.T) {
	got := Stacks()
	if len(got) != 1 || got[0] != "node-sqlite" {
		t.Fatalf("Stacks() = %v, want [node-sqlite]", got)
	}
	if !strings.Contains(General(), "Repo rules") {
		t.Error("the general guide does not explain the repo rules")
	}
	// An agent that is asked for deploys from a workflow finds the steps here.
	for _, want := range []string{"## Deploy from a GitHub workflow", "sudo berth remote-deploy add", "deployed_by_workflow", "ssh-keygen -F"} {
		if !strings.Contains(General(), want) {
			t.Errorf("the general guide does not mention %q", want)
		}
	}
}

// The user runs these commands as root, from the README or as an agent
// prepared them from the guide. Both must show the same ones.
func TestDataCommandsAreTheSameEverywhere(t *testing.T) {
	commands := []string{
		"dir=/srv/berth/shop.example.com/repo",
		"sudo docker compose --project-directory $dir stop",
		"sudo docker compose --project-directory $dir cp ~/app.db app:/app/data/app.db",
		"sudo docker compose --project-directory $dir run --rm --no-deps --user root --entrypoint chown app --reference=/app/data /app/data/app.db",
		"sudo docker compose --project-directory $dir start",
		"sudo docker compose --project-directory $dir run --rm --no-deps --user root --entrypoint rm app -f /app/data/app.db-wal /app/data/app.db-shm",
	}
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"README.md": string(readme), "the general guide": General()} {
		for _, c := range commands {
			if !strings.Contains(text, c) {
				t.Errorf("%s lacks the command %q", name, c)
			}
		}
		// Only root can enter a deployment's folder.
		if strings.Contains(text, "cd /srv/berth") {
			t.Errorf("%s changes into a deployment's folder, which only root can do", name)
		}
	}
}

// Every project should get the same workflow file. The guide and the README
// show the one that "berth remote-deploy add" prints, with example values.
func TestWorkflowIsTheSameEverywhere(t *testing.T) {
	workflow := Workflow("shop.example.com", "main", "ssh-ed25519 AAAA...", "203.0.113.10")
	// In both files the workflow is a code block inside a numbered step.
	indented := "   " + strings.ReplaceAll(strings.TrimRight(workflow, "\n"), "\n", "\n   ")
	if !strings.Contains(General(), indented) {
		t.Errorf("the general guide does not show this workflow:\n%s", workflow)
	}
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), indented) {
		t.Errorf("the README does not show this workflow:\n%s", workflow)
	}
	// The server is checked against its host key, and nothing else is trusted.
	for _, want := range []string{"StrictHostKeyChecking=yes", `echo "* $BERTH_HOST_KEY" > known_hosts`, `branches: ["main"]`, "concurrency: berth-shop.example.com"} {
		if !strings.Contains(workflow, want) {
			t.Errorf("the workflow lacks %q", want)
		}
	}
	if strings.Contains(workflow, "accept-new") {
		t.Error("the workflow trusts whatever host key it is shown")
	}
}

func TestGetUnknown(t *testing.T) {
	for _, stack := range []string{"", "rails", "..", "node-sqlite/..", "general.md"} {
		if _, err := Get(stack); err == nil {
			t.Errorf("Get(%q) returned no error", stack)
		}
	}
}

func TestNodeSqlite(t *testing.T) {
	g, err := Get("node-sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if g.Text == "" {
		t.Error("the guide has no text")
	}
	files := map[string]string{}
	for _, f := range g.Files {
		files[f.Path] = f.Content
	}
	for _, path := range []string{"Dockerfile", "compose.yml", ".dockerignore"} {
		content, ok := files[path]
		if !ok {
			t.Errorf("the guide has no %s", path)
			continue
		}
		// The first line shows which projects use an old template.
		if first, _, _ := strings.Cut(content, "\n"); first != "# berth: node-sqlite v1" {
			t.Errorf("%s starts with %q, not the template version", path, first)
		}
	}
	if len(files) != 3 {
		t.Errorf("the guide has %d files, want 3", len(files))
	}
	if !checks.DockerignoreExcludesEnv([]byte(files[".dockerignore"])) {
		t.Error("the .dockerignore template does not exclude .env")
	}
	if !strings.Contains(files["Dockerfile"], "\nUSER node\n") {
		t.Error("the Dockerfile template does not switch to a non-root user")
	}
}

// TestTemplatePassesRepoRules runs the real repo rules on the Compose
// template. It is skipped where Docker Compose is not installed.
func TestTemplatePassesRepoRules(t *testing.T) {
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose is not available")
	}
	g, err := Get("node-sqlite")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	repo := checks.Repo{AppPort: checks.PlaceholderPort}
	for _, f := range g.Files {
		if err := os.WriteFile(filepath.Join(dir, f.Path), []byte(f.Content), 0o644); err != nil {
			t.Fatal(err)
		}
		if f.Path == ".dockerignore" {
			repo.Dockerignore = []byte(f.Content)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_PORT="+strconv.Itoa(checks.PlaceholderPort)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("docker", "compose", "-p", "berth-guide-test", "-f", "compose.yml", "config", "--format", "json")
	cmd.Dir = dir
	repo.ComposeConfig, err = cmd.Output()
	if err != nil {
		t.Fatalf("docker compose config failed: %v", err)
	}
	problems, err := repo.Problems()
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Errorf("the template breaks the repo rules: %v", problems)
	}
}
