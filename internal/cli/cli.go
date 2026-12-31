// Package cli is the berth command line. Commands that manage projects talk
// to the worker over its Unix socket; "check" runs on its own, on any
// machine, and so does "guide".
package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
)

const usage = `Berth deploys trusted Docker Compose projects from GitHub to this server,
each at its own HTTPS URL.

On the server (run with sudo):
  berth deploy <owner/repo>           Deploy: add a deployment or update one
  berth deploy <url>                  Update the deployment at that URL
  berth list                          All deployments
  berth status <target>               Last deploy, health and .env names
  berth logs <target>                 Last 200 lines of app output
  berth env <target> [...]            Show or set .env values (see below)
  berth remove <target>               Delete a deployment and its data
  berth config                        Show the two settings
  berth config set default_domain <domain>      The domain suggested for new URLs
  berth config set allowed_owners <owner,owner> The GitHub owners an agent may add deployments for
  berth mcp-key [add <key> | remove <n>]  Show or change which SSH keys an agent may connect with
  berth remote-deploy [add <url> <key> | remove <n>]
                                      Show or change which SSH keys may deploy from outside,
                                      such as from a GitHub workflow; each key deploys one URL
  berth redirect [add <url> <hostname> | remove <url> <hostname>]
                                      Show or change which other hostnames redirect to a
                                      deployment, such as example.com to www.example.com
  berth setup                         Set up or repair Berth itself

A <target> is a URL such as shop.example.com, or a repo such as you/shop.

Anywhere:
  berth check [dir]                   Check a repo against the repo rules
  berth guide [stack]                 How to package a project, with template files
  berth version

Options for deploy:
  --url <url>        The deployment to update, or the URL of a new one
  --branch <branch>  The branch of a new deployment; the default is main

Setting .env values:
  berth env <target>                  List the names that are set and missing
  berth env <target> KEY              Ask for the value without showing it
  berth env <target> KEY=VALUE        Set it directly (stays in shell history and sudo's log)
  berth env <target> --generate KEY   Store a new random secret
  berth env <target> --unset KEY      Remove a value
Changes apply at the next deploy. Values are never shown again.
`

// stdin is shared, so that several prompts in a row don't lose input.
var stdin = bufio.NewReader(os.Stdin)

// Main runs a command and returns the exit code.
func Main(args []string, version string) int {
	if len(args) == 0 {
		fmt.Print(usage)
		return 0
	}
	cmd, args := args[0], args[1:]
	var err error
	switch cmd {
	case "help", "-h", "--help":
		fmt.Print(usage)
	case "version", "--version":
		fmt.Println("berth", version)
	case "check":
		err = cmdCheck(args)
	case "guide":
		err = cmdGuide(args)
	case "config":
		err = cmdConfig(args)
	case "mcp-key":
		err = cmdMcpKey(args)
	case "remote-deploy":
		err = cmdRemoteDeploy(args)
	case "redirect":
		err = cmdRedirect(args)
	case "mcp":
		// Started by SSH for an agent, not typed by a person.
		err = runMcp(version)
	case "env":
		err = cmdEnv(args)
	case "deploy":
		err = cmdDeploy(args)
	case "status":
		err = cmdStatus(args)
	case "logs":
		err = cmdLogs(args)
	case "list":
		err = cmdList(args)
	case "remove":
		err = cmdRemove(args)
	case "setup":
		err = runSetup(version, args)
	case "worker":
		err = runWorker()
	default:
		fmt.Fprintf(os.Stderr, "berth: unknown command %q\n\n%s", sanitize(cmd), usage)
		return 2
	}
	if err != nil {
		if msg := err.Error(); msg != "" {
			fmt.Fprintln(os.Stderr, "berth:", sanitize(msg))
		}
		var coded exitError
		if errors.As(err, &coded) {
			return coded.code
		}
		return 1
	}
	return 0
}

// exitBusy is the exit code of "berth setup" when it changed nothing
// because a deploy is running. install.sh tells it from a failed setup, and
// then puts the previous version back without restarting anything.
const exitBusy = 3

// exitError ends a command with an exit code other than 1.
type exitError struct {
	code int
	err  error
}

func (e exitError) Error() string { return e.err.Error() }

// errSilent ends a command with exit code 1 after it has printed its own
// explanation.
type errSilent struct{}

func (errSilent) Error() string { return "" }

func usageError(text string) error {
	return fmt.Errorf("usage: %s", text)
}

// sanitize makes text from the server safe to print. App logs and build
// output are untrusted and could carry terminal escape sequences.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return -1
		case r < 0x20 || (r >= 0x7f && r < 0xa0):
			return '?'
		}
		return r
	}, s)
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n  ")
}
