// Package cli is the berth command line. Commands that manage projects talk
// to the worker over its Unix socket; "check" runs on its own, on any
// machine.
package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

const usage = `Berth deploys trusted Docker Compose projects from GitHub to this server.

On the server (run with sudo):
  berth domain add <domain>               Register a domain whose wildcard record points here
  berth create <name> <repo> <hostname>   Add a project; prints its deploy key
  berth env <name> [...]                  Show or set .env values (see below)
  berth deploy <name>                     Deploy or redeploy the main branch
  berth status <name>                     Last deploy, health and .env names
  berth logs <name>                       Last 200 lines of app output
  berth list                              All projects and registered domains
  berth remove <name>                     Stop and remove a project and its site; keeps volumes
  berth setup [--email <address>]         Set up or repair Berth itself

Anywhere:
  berth check [dir]                       Check a repo against the repo rules
  berth version

Setting .env values:
  berth env <name>                        List the names that are set and missing
  berth env <name> KEY                    Ask for the value without showing it
  berth env <name> KEY=VALUE              Set it directly (stays in shell history)
  berth env <name> --generate KEY         Store a new random secret
  berth env <name> --unset KEY            Remove a value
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
	case "domain":
		err = cmdDomain(args)
	case "create":
		err = cmdCreate(args)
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
		return 1
	}
	return 0
}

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
