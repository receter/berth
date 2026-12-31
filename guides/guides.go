// Package guides holds the Docker guides: Berth's advice on how to package
// a project. They are built into the binary, so the advice an agent reads
// always matches the checks of the server it came from.
package guides

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

//go:embed general.md all:node-sqlite
var files embed.FS

// File is a template that belongs to a stack guide.
type File struct {
	// Path is where the file goes in a project's repo.
	Path    string `json:"path"`
	Content string `json:"content"`
}

// Guide is the advice for one stack, with its template files.
type Guide struct {
	Stack string
	Text  string
	Files []File
}

// General returns the guide that applies to every project.
func General() string {
	data, err := files.ReadFile("general.md")
	if err != nil {
		panic(err) // the file is embedded, so this cannot happen
	}
	return string(data)
}

// Workflow returns the GitHub workflow that deploys one deployment whenever
// its branch is pushed. The general guide, the README and "berth
// remote-deploy add" all show this text, so that every project gets the
// same file. The arguments are validated values or come from the server
// itself; hostKey is a key type and a key, such as "ssh-ed25519 AAAA...".
func Workflow(url, branch, hostKey, address string) string {
	return `name: Deploy
on:
  push:
    branches: ["` + branch + `"]
jobs:
  deploy:
    runs-on: ubuntu-latest
    concurrency: berth-` + url + `
    steps:
      - name: Deploy with Berth
        env:
          BERTH_DEPLOY_KEY: ${{ secrets.BERTH_DEPLOY_KEY }}
          BERTH_HOST_KEY: ` + hostKey + `
        run: |
          install -m 600 /dev/null key
          echo "$BERTH_DEPLOY_KEY" > key
          echo "* $BERTH_HOST_KEY" > known_hosts
          ssh -T -i key -o UserKnownHostsFile=known_hosts -o StrictHostKeyChecking=yes berth-deploy@` + address + `
`
}

// Stacks lists the stacks that have a guide.
func Stacks() []string {
	entries, err := files.ReadDir(".")
	if err != nil {
		panic(err)
	}
	var stacks []string
	for _, e := range entries {
		if e.IsDir() {
			stacks = append(stacks, e.Name())
		}
	}
	sort.Strings(stacks)
	return stacks
}

// Get returns the guide for a stack. The name is compared with the list of
// stacks, so it is never used as a path.
func Get(stack string) (Guide, error) {
	known := false
	for _, s := range Stacks() {
		known = known || s == stack
	}
	if !known {
		return Guide{}, fmt.Errorf("there is no guide for %q; the guides are: %s", stack, strings.Join(Stacks(), ", "))
	}
	g := Guide{Stack: stack}
	entries, err := fs.ReadDir(files, stack)
	if err != nil {
		return Guide{}, err
	}
	for _, e := range entries {
		data, err := files.ReadFile(stack + "/" + e.Name())
		if err != nil {
			return Guide{}, err
		}
		if e.Name() == "guide.md" {
			g.Text = string(data)
			continue
		}
		g.Files = append(g.Files, File{Path: repoPath(e.Name()), Content: string(data)})
	}
	return g, nil
}

// repoPath is where a template goes in a project. The dockerignore template
// has no leading dot here, so that it does not apply to Berth's own repo.
func repoPath(name string) string {
	if name == "dockerignore" {
		return ".dockerignore"
	}
	return name
}
