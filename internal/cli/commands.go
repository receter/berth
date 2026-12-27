package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/receter/berth/internal/api"
)

func cmdDomain(args []string) error {
	if len(args) != 2 || args[0] != "add" {
		return usageError("berth domain add <domain>\n  for example: berth domain add example.com")
	}
	r, err := call[api.DomainResponse](api.Domain, api.DomainRequest{Domain: args[1]})
	if err != nil {
		return err
	}
	fmt.Printf("Registered %s: its wildcard record points to this server.\n", r.Domain)
	fmt.Printf("Projects can now use %s and names one level below it, such as app.%s.\n", r.Domain, r.Domain)
	fmt.Printf("The bare domain %s needs a DNS record of its own.\n", r.Domain)
	return nil
}

func cmdCreate(args []string) error {
	if len(args) != 3 {
		return usageError("berth create <name> <repo> <hostname>\n  for example: berth create troopers git@github.com:you/troopers.git troopers.example.com")
	}
	r, err := call[api.CreateResponse](api.Create, api.CreateRequest{Name: args[0], Repo: args[1], Hostname: args[2]})
	if err != nil {
		return err
	}
	fmt.Printf("Created project %s for https://%s/, on local port %d.\n\n", r.Name, r.Hostname, r.Port)
	fmt.Printf("Add its deploy key to the repo. Read-only is the default. On your dev machine:\n\n")
	fmt.Printf("  echo '%s' | gh repo deploy-key add - --repo %s --title berth-%s\n\n", r.PublicKey, r.RepoSlug, r.Name)
	fmt.Printf("Then deploy it here:\n\n  sudo berth deploy %s\n", r.Name)
	return nil
}

func cmdEnv(args []string) error {
	const use = "berth env <name> [KEY | KEY=VALUE | --generate KEY | --unset KEY]..."
	if len(args) == 0 {
		return usageError(use)
	}
	req := api.EnvRequest{Name: args[0], Set: map[string]string{}}
	var ask []string
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--generate" || a == "--unset":
			if i+1 == len(args) {
				return usageError(use)
			}
			i++
			if a == "--generate" {
				req.Generate = append(req.Generate, args[i])
			} else {
				req.Unset = append(req.Unset, args[i])
			}
		case strings.HasPrefix(a, "-"):
			return usageError(use)
		case strings.Contains(a, "="):
			key, value, _ := strings.Cut(a, "=")
			req.Set[key] = value
		default:
			ask = append(ask, a)
		}
	}
	for _, key := range ask {
		value, err := readValue(fmt.Sprintf("Value for %s (hidden): ", key))
		if err != nil {
			return err
		}
		req.Set[key] = value
	}
	changed := len(req.Set)+len(req.Generate)+len(req.Unset) > 0
	r, err := call[api.EnvResponse](api.Env, req)
	if err != nil {
		return err
	}
	fmt.Printf("Set:     %s\n", orNone(r.Set))
	fmt.Printf("Missing: %s\n", orNone(r.Missing))
	if changed {
		fmt.Printf("\nSaved. Run \"sudo berth deploy %s\" to apply the change.\n", req.Name)
		fmt.Println("Until then the app still runs with the old values, and \"berth logs\" no longer masks them.")
	}
	return nil
}

// readValue reads one value: hidden in a terminal, otherwise one line of
// standard input.
func readValue(prompt string) (string, error) {
	if isTerminal(os.Stdin) {
		return readHidden(prompt)
	}
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no value on standard input")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

var steps = []struct{ name, text string }{
	{api.StepFetch, "Fetching the main branch"},
	{api.StepCheck, "Checking the repo"},
	{api.StepBuild, "Building images"},
	{api.StepStart, "Starting containers"},
	{api.StepHealth, "Waiting for the app to answer"},
	{api.StepSite, "Setting up the site"},
	{api.StepCleanup, "Cleaning up old images"},
}

func cmdDeploy(args []string) error {
	if len(args) != 1 {
		return usageError("berth deploy <name>")
	}
	name := args[0]
	for attempt := 1; ; attempt++ {
		started, err := call[api.DeployResponse](api.Deploy, api.NameRequest{Name: name})
		if err != nil {
			return err
		}
		fmt.Printf("Deploy #%d of %s\n", started.DeployID, name)
		st, err := follow(name, started.DeployID)
		if err != nil {
			return err
		}
		d := st.Deploy
		if d.Status == api.DeploySucceeded {
			fmt.Printf("\nDeployed %s. Live at https://%s/\n", short(d.Commit), st.Hostname)
			return nil
		}
		// In a terminal, ask for missing values and carry on.
		if len(d.Missing) > 0 && isTerminal(os.Stdin) && attempt <= 3 {
			if err := askMissing(name, d.Missing); err != nil {
				return err
			}
			continue
		}
		fmt.Fprintf(os.Stderr, "\nDeploy failed at step %q:\n%s\n", d.Step, indent(sanitize(d.Error)))
		switch {
		case len(d.Missing) > 0:
			fmt.Fprintf(os.Stderr, "\nSet them with \"sudo berth env %s %s\", then deploy again.\n", name, strings.Join(d.Missing, " "))
		case d.Log != "":
			fmt.Fprintf(os.Stderr, "\nLast lines of the deploy log:\n%s\n", indent(sanitize(d.Log)))
		}
		return errSilent{}
	}
}

// follow prints each step of a deploy as it starts and returns the final
// status.
func follow(name string, id int64) (api.StatusResponse, error) {
	printed := 0
	for {
		st, err := call[api.StatusResponse](api.Status, api.NameRequest{Name: name})
		if err != nil {
			return st, err
		}
		d := st.Deploy
		if d == nil || d.ID != id {
			return st, errors.New("lost track of the deploy; see \"berth status\"")
		}
		// Quick steps can pass between two polls, so print every step up to
		// the current one.
		current := -1
		for i, s := range steps {
			if s.name == d.Step {
				current = i
			}
		}
		for ; printed <= current; printed++ {
			fmt.Printf("  %s\n", steps[printed].text)
		}
		if d.Status != api.DeployRunning {
			return st, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func askMissing(name string, missing []string) error {
	fmt.Printf("\nThese names from .env.example have no value yet. Input is hidden.\nLeave one empty to have Berth generate a random secret for it.\n\n")
	req := api.EnvRequest{Name: name, Set: map[string]string{}}
	for _, key := range missing {
		value, err := readHidden(fmt.Sprintf("  %s: ", key))
		if err != nil {
			return err
		}
		if value == "" {
			req.Generate = append(req.Generate, key)
		} else {
			req.Set[key] = value
		}
	}
	if _, err := call[api.EnvResponse](api.Env, req); err != nil {
		return err
	}
	fmt.Println("\nSaved. Continuing.")
	return nil
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func cmdStatus(args []string) error {
	if len(args) != 1 {
		return usageError("berth status <name>")
	}
	st, err := call[api.StatusResponse](api.Status, api.NameRequest{Name: args[0]})
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "Project\t%s\n", st.Name)
	fmt.Fprintf(w, "Repo\t%s\n", st.Repo)
	site := "not set up yet; that happens at the first successful deploy"
	if st.SiteLive {
		site = "live"
	}
	fmt.Fprintf(w, "Address\thttps://%s/\n", st.Hostname)
	fmt.Fprintf(w, "Site\t%s\n", site)
	fmt.Fprintf(w, "Local address\thttp://127.0.0.1:%d/\n", st.Port)
	fmt.Fprintf(w, "App health\t%s\n", st.Health)
	if st.LiveCommit != "" {
		fmt.Fprintf(w, "Running commit\t%s\n", short(st.LiveCommit))
	}
	if d := st.Deploy; d == nil {
		fmt.Fprintf(w, "Last deploy\tnone yet\n")
	} else {
		line := fmt.Sprintf("#%d %s", d.ID, d.Status)
		if d.Status != api.DeploySucceeded {
			line += fmt.Sprintf(" at step %q", d.Step)
		}
		if d.Commit != "" {
			line += ", commit " + short(d.Commit)
		}
		fmt.Fprintf(w, "Last deploy\t%s, started %s\n", line, d.StartedAt)
	}
	fmt.Fprintf(w, ".env set\t%s\n", orNone(st.EnvSet))
	fmt.Fprintf(w, ".env missing\t%s\n", orNone(st.EnvMissing))
	fmt.Fprintf(w, "Deploy key\t%s\n", st.PublicKey)
	w.Flush()
	if d := st.Deploy; d != nil && d.Status == api.DeployFailed {
		fmt.Printf("\nThe last deploy failed:\n%s\n", indent(sanitize(d.Error)))
		if d.Log != "" {
			fmt.Printf("\nLast lines of its log:\n%s\n", indent(sanitize(d.Log)))
		}
	}
	return nil
}

func cmdLogs(args []string) error {
	if len(args) != 1 {
		return usageError("berth logs <name>")
	}
	r, err := call[api.LogsResponse](api.Logs, api.NameRequest{Name: args[0]})
	if err != nil {
		return err
	}
	if r.Lines == "" {
		fmt.Fprintln(os.Stderr, "No output yet.")
		return nil
	}
	fmt.Println(sanitize(r.Lines))
	return nil
}

func cmdList(args []string) error {
	if len(args) != 0 {
		return usageError("berth list")
	}
	r, err := call[api.ListResponse](api.List, struct{}{})
	if err != nil {
		return err
	}
	domains := "none yet; add one with \"berth domain add <domain>\""
	if len(r.Domains) > 0 {
		domains = strings.Join(r.Domains, ", ")
	}
	if len(r.Projects) == 0 {
		fmt.Printf("No projects yet. Add one with \"berth create\".\n\nRegistered domains: %s\n", domains)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tADDRESS\tLOCAL PORT\tCOMMIT\tAPP HEALTH")
	for _, p := range r.Projects {
		commit := short(p.LiveCommit)
		if commit == "" {
			commit = "-"
		}
		fmt.Fprintf(w, "%s\thttps://%s/\t%d\t%s\t%s\n", p.Name, p.Hostname, p.Port, commit, p.Health)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Printf("\nRegistered domains: %s\n", domains)
	return nil
}

func cmdRemove(args []string) error {
	const use = "berth remove <name> [--yes]"
	yes := false
	var names []string
	for _, a := range args {
		switch {
		case a == "--yes" || a == "-y":
			yes = true
		case strings.HasPrefix(a, "-"):
			return usageError(use)
		default:
			names = append(names, a)
		}
	}
	if len(names) != 1 {
		return usageError(use)
	}
	name := names[0]
	if !yes {
		fmt.Printf("This stops %s and deletes its site, certificate, checkout, .env and deploy key.\nDocker volumes, and the data in them, are kept.\nType the project name to confirm: ", sanitize(name))
		line, _ := stdin.ReadString('\n')
		if strings.TrimSpace(line) != name {
			return errors.New("not confirmed; nothing was removed")
		}
	}
	if _, err := call[struct{}](api.Remove, api.NameRequest{Name: name}); err != nil {
		return err
	}
	fmt.Printf("Removed %s. Its volumes are still there; see \"docker volume ls\".\nYou can now delete the deploy key berth-%s from the repo on GitHub.\n", name, name)
	return nil
}
