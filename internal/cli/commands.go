package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/receter/berth/guides"
	"github.com/receter/berth/internal/api"
	"github.com/receter/berth/internal/client"
	"github.com/receter/berth/internal/config"
	"github.com/receter/berth/internal/ids"
)

// isRepo tells "owner/name" from a URL. Hostnames have no slash once the
// scheme and a trailing slash are gone.
func isRepo(target string) bool {
	return strings.Contains(ids.URLHost(target), "/")
}

func listDeployments() (api.ListResponse, error) {
	return client.Call[api.ListResponse](api.List, struct{}{})
}

func ofRepo(all []api.Deployment, repo string) []api.Deployment {
	var out []api.Deployment
	for _, d := range all {
		if strings.EqualFold(d.Repo, repo) {
			out = append(out, d)
		}
	}
	return out
}

func find(all []api.Deployment, hostname string) *api.Deployment {
	for i := range all {
		if all[i].Hostname == hostname {
			return &all[i]
		}
	}
	return nil
}

// resolve turns a target, which is a URL or a repo, into one deployment. If
// a repo has several, it asks which one, and without a terminal it refuses.
func resolve(target string) (api.Deployment, error) {
	list, err := listDeployments()
	if err != nil {
		return api.Deployment{}, err
	}
	if !isRepo(target) {
		host := ids.URLHost(target)
		if d := find(list.Deployments, host); d != nil {
			return *d, nil
		}
		return api.Deployment{}, fmt.Errorf("there is no deployment at %s; see \"berth list\"", host)
	}
	mine := ofRepo(list.Deployments, target)
	switch {
	case len(mine) == 0:
		return api.Deployment{}, fmt.Errorf("there is no deployment of %s; see \"berth list\"", target)
	case len(mine) == 1:
		return mine[0], nil
	case !isTerminal(os.Stdin):
		return api.Deployment{}, fmt.Errorf("%s has several deployments; give the URL of one: %s", target, strings.Join(hostnames(mine), ", "))
	}
	n, err := choose(mine, false)
	if err != nil {
		return api.Deployment{}, err
	}
	return mine[n], nil
}

func hostnames(ds []api.Deployment) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.Hostname
	}
	return out
}

// choose shows a numbered list and returns the index that was picked;
// len(ds) stands for "new deployment". There is no default, so pressing
// Enter by habit picks nothing.
func choose(ds []api.Deployment, withNew bool) (int, error) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	for i, d := range ds {
		fmt.Fprintf(w, "  %d) %s\t%s\t%s\n", i+1, d.Hostname, d.Branch, lastDeployed(d))
	}
	count := len(ds)
	if withNew {
		count++
		fmt.Fprintf(w, "  %d) new deployment\t\t\n", count)
	}
	w.Flush()
	for {
		answer, err := ask("  Number: ")
		if err != nil {
			return 0, err
		}
		if n, err := strconv.Atoi(answer); err == nil && n >= 1 && n <= count {
			return n - 1, nil
		}
		fmt.Printf("  Type a number from 1 to %d, or press Ctrl-C to stop.\n", count)
	}
}

// ask prompts for one line.
func ask(prompt string) (string, error) {
	fmt.Print(prompt)
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		fmt.Println()
		return "", errors.New("no answer; stopped")
	}
	return strings.TrimSpace(line), nil
}

func lastDeployed(d api.Deployment) string {
	switch {
	case d.Deploy != nil && d.Deploy.Status == api.DeployRunning:
		return "deploying now"
	case d.LiveCommit == "":
		return "not deployed yet"
	case d.Deploy == nil:
		return "deployed"
	}
	when := ago(d.Deploy.FinishedAt, time.Now())
	if d.Deploy.Status == api.DeployFailed {
		return "last deploy failed " + when
	}
	return "deployed " + when
}

// ago turns a timestamp into "2 days ago".
func ago(timestamp string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return "at an unknown time"
	}
	d := now.Sub(t)
	unit := func(n int, name string) string {
		if n == 1 {
			return "1 " + name + " ago"
		}
		return strconv.Itoa(n) + " " + name + "s ago"
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return unit(int(d/time.Minute), "minute")
	case d < 24*time.Hour:
		return unit(int(d/time.Hour), "hour")
	default:
		return unit(int(d/(24*time.Hour)), "day")
	}
}

// suggestURL is the repo name on the default domain, unless there is no
// default domain or that URL is taken.
func suggestURL(repo string, list api.ListResponse) string {
	_, name, ok := strings.Cut(repo, "/")
	if !ok || list.DefaultDomain == "" {
		return ""
	}
	label := strings.Trim(strings.NewReplacer("_", "-", ".", "-").Replace(strings.ToLower(name)), "-")
	if label == "" {
		return ""
	}
	url := label + "." + list.DefaultDomain
	if find(list.Deployments, url) != nil {
		return ""
	}
	return url
}

const deployUsage = `berth deploy <owner/repo> [--url <url>] [--branch <branch>]
       berth deploy <url>

  In a terminal, the first form asks which deployment of the repo to update, or adds a new one.
  Without a terminal, give the URL of an existing deployment.`

func cmdDeploy(args []string) error {
	var target, url, branch string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "--url" || a == "--branch") && i+1 < len(args):
			i++
			if a == "--url" {
				url = args[i]
			} else {
				branch = args[i]
			}
		case strings.HasPrefix(a, "-") || target != "":
			return usageError(deployUsage)
		default:
			target = a
		}
	}
	repo := ""
	switch {
	case target == "" && url == "":
		return usageError(deployUsage)
	case target != "" && isRepo(target):
		repo = target
	case target != "" && url != "":
		return usageError(deployUsage)
	case target != "":
		url = target
	}
	url = ids.URLHost(url)
	interactive := isTerminal(os.Stdin)

	list, err := listDeployments()
	if err != nil {
		return err
	}

	// A URL that names an existing deployment: deploy it.
	if url != "" {
		if d := find(list.Deployments, url); d != nil {
			if repo != "" && !strings.EqualFold(d.Repo, repo) {
				return fmt.Errorf("%s is a deployment of %s, not of %s", url, d.Repo, repo)
			}
			return deployExisting(*d, branch, interactive)
		}
		// Only a person at a terminal can add a deployment here, so a typo
		// in a script cannot create one.
		if !interactive {
			return fmt.Errorf("there is no deployment at %s. New deployments are added in a terminal, or by an agent with create_deployment", url)
		}
		if repo == "" {
			return fmt.Errorf("there is no deployment at %s. To add one, name its repo: berth deploy <owner/repo> --url %s", url, url)
		}
		return deployNew(repo, url, branch, list)
	}

	// Only a repo: ask which deployment, or add the first one.
	if !interactive {
		if mine := ofRepo(list.Deployments, repo); len(mine) > 0 {
			return fmt.Errorf("without a terminal, say which deployment with --url: %s", strings.Join(hostnames(mine), ", "))
		}
		return fmt.Errorf("there is no deployment of %s. New deployments are added in a terminal, or by an agent with create_deployment", repo)
	}
	mine := ofRepo(list.Deployments, repo)
	if len(mine) == 0 {
		return deployNew(repo, "", branch, list)
	}
	n, err := choose(mine, true)
	if err != nil {
		return err
	}
	if n == len(mine) {
		return deployNew(repo, "", branch, list)
	}
	return deployExisting(mine[n], branch, interactive)
}

// deployNew asks for what a new deployment needs, adds it and deploys it.
func deployNew(repo, url, branch string, list api.ListResponse) error {
	askURL, branchGiven := url == "", branch
	for {
		if askURL {
			suggestion := suggestURL(repo, list)
			prompt := "  URL: "
			if suggestion != "" {
				prompt = fmt.Sprintf("  URL (%s): ", suggestion)
			}
			answer, err := ask(prompt)
			if err != nil {
				return err
			}
			if url = ids.URLHost(answer); url == "" {
				url = suggestion
			}
			if url == "" {
				continue
			}
			// Say what is wrong with the URL before asking anything else.
			if _, err := ids.ParseHostname(url); err != nil {
				fmt.Printf("  %s\n", capitalize(err.Error()))
				continue
			}
		}
		if branch == "" {
			answer, err := ask("  Branch (main): ")
			if err != nil {
				return err
			}
			if branch = answer; branch == "" {
				branch = "main"
			}
		}
		d, err := client.Call[api.Deployment](api.Create, api.CreateRequest{Repo: repo, Hostname: url, Branch: branch})
		if err == nil {
			showKey(d)
			if _, err := ask("  "); err != nil {
				return err
			}
			return deployExisting(d, "", true)
		}
		// A wrong answer is asked again; a wrong argument ends the command.
		if !askURL {
			return err
		}
		fmt.Printf("  %s\n", capitalize(sanitize(err.Error())))
		branch = branchGiven
	}
}

func showKey(d api.Deployment) {
	fmt.Printf("  Add this read-only deploy key to GitHub, then press Enter:\n    %s\n    %s\n", d.PublicKey, d.KeysURL)
}

// deployExisting deploys a deployment that exists. Before its first deploy,
// a person at a terminal gets the chance to add the key or correct the
// branch instead of seeing the deploy fail.
func deployExisting(d api.Deployment, branch string, interactive bool) error {
	if branch != "" && branch != d.Branch {
		if d.LiveCommit != "" {
			return fmt.Errorf("%s is deployed from the branch %q, and a deployment keeps its branch", d.Hostname, d.Branch)
		}
		updated, err := client.Call[api.Deployment](api.Create, api.CreateRequest{Repo: d.Repo, Hostname: d.Hostname, Branch: branch})
		if err != nil {
			return err
		}
		d = updated
	}
	if d.LiveCommit == "" && interactive {
		var err error
		if d, err = ensureAccess(d); err != nil {
			return err
		}
	}
	return runDeploy(d.Hostname, interactive)
}

// ensureAccess waits until the deploy key works and the branch exists.
func ensureAccess(d api.Deployment) (api.Deployment, error) {
	for {
		access, err := client.Call[api.AccessResponse](api.Access, api.Target{Hostname: d.Hostname})
		if err != nil || access.OK {
			return d, err
		}
		// Waiting for the key would not help here.
		if access.Problem == api.ProblemUnreachable {
			return d, errors.New(access.Message)
		}
		fmt.Printf("  %s.\n", capitalize(sanitize(access.Message)))
		if access.Problem == api.ProblemBranch {
			answer, err := ask("  Branch: ")
			if err != nil {
				return d, err
			}
			if answer == "" {
				continue
			}
			updated, err := client.Call[api.Deployment](api.Create, api.CreateRequest{Repo: d.Repo, Hostname: d.Hostname, Branch: answer})
			if err != nil {
				fmt.Printf("  %s\n", capitalize(sanitize(err.Error())))
				continue
			}
			d = updated
			continue
		}
		showKey(d)
		if _, err := ask("  "); err != nil {
			return d, err
		}
	}
}

var steps = []struct{ name, text string }{
	{api.StepFetch, "Fetching the code"},
	{api.StepCheck, "Checking the repo"},
	{api.StepBuild, "Building images"},
	{api.StepStart, "Starting containers"},
	{api.StepHealth, "Waiting for the app to answer"},
	{api.StepSite, "Setting up the site"},
	{api.StepCleanup, "Cleaning up old images"},
}

// runDeploy starts a deploy and follows it to the end. In a terminal it
// asks for missing .env values and carries on.
func runDeploy(hostname string, interactive bool) error {
	for attempt := 1; ; attempt++ {
		started, err := client.Call[api.DeployResponse](api.Deploy, api.Target{Hostname: hostname})
		if err != nil {
			return err
		}
		st, err := follow(hostname, started.DeployID)
		if err != nil {
			return err
		}
		d := st.Deploy
		if d.Status == api.DeploySucceeded {
			fmt.Printf("  Live at https://%s\n", st.Hostname)
			return nil
		}
		if len(d.Missing) > 0 && interactive && attempt <= 3 {
			if err := askMissing(hostname, d.Missing); err != nil {
				return err
			}
			continue
		}
		fmt.Fprintf(os.Stderr, "\nThe deploy failed at step %q:\n%s\n", d.Step, indent(sanitize(d.Error)))
		switch {
		case len(d.Missing) > 0:
			fmt.Fprintf(os.Stderr, "\nSet them with \"sudo berth env %s %s\", then deploy again.\n", hostname, strings.Join(d.Missing, " "))
		case d.Log != "":
			fmt.Fprintf(os.Stderr, "\nLast lines of the deploy log:\n%s\n", indent(sanitize(d.Log)))
		}
		return errSilent{}
	}
}

// follow prints each step of a deploy as it starts and returns the final
// status.
func follow(hostname string, id int64) (api.StatusResponse, error) {
	printed := 0
	for {
		st, err := client.Call[api.StatusResponse](api.Status, api.Target{Hostname: hostname})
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

func askMissing(hostname string, missing []string) error {
	req := api.EnvRequest{Hostname: hostname, Set: map[string]string{}}
	for _, key := range missing {
		value, err := readHidden(fmt.Sprintf("  %s (Enter to generate): ", key))
		if err != nil {
			return err
		}
		if value == "" {
			req.Generate = append(req.Generate, key)
		} else {
			req.Set[key] = value
		}
	}
	_, err := client.Call[api.EnvResponse](api.Env, req)
	return err
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func cmdEnv(args []string) error {
	const use = "berth env <url or owner/repo> [KEY | KEY=VALUE | --generate KEY | --unset KEY]..."
	if len(args) == 0 {
		return usageError(use)
	}
	req := api.EnvRequest{Set: map[string]string{}}
	var askFor []string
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
			askFor = append(askFor, a)
		}
	}
	d, err := resolve(args[0])
	if err != nil {
		return err
	}
	req.Hostname = d.Hostname
	for _, key := range askFor {
		value, err := readValue(fmt.Sprintf("Value for %s (hidden): ", key))
		if err != nil {
			return err
		}
		req.Set[key] = value
	}
	changed := len(req.Set)+len(req.Generate)+len(req.Unset) > 0
	r, err := client.Call[api.EnvResponse](api.Env, req)
	if err != nil {
		return err
	}
	fmt.Printf("Set:     %s\n", orNone(r.Set))
	fmt.Printf("Missing: %s\n", orNone(r.Missing))
	if changed {
		fmt.Printf("\nSaved. Run \"sudo berth deploy %s\" to apply the change.\n", d.Hostname)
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

func cmdStatus(args []string) error {
	if len(args) != 1 {
		return usageError("berth status <url or owner/repo>")
	}
	d, err := resolve(args[0])
	if err != nil {
		return err
	}
	st, err := client.Call[api.StatusResponse](api.Status, api.Target{Hostname: d.Hostname})
	if err != nil {
		return err
	}
	site := "not live yet"
	if st.SiteLive {
		site = "live"
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "URL\thttps://%s\n", st.Hostname)
	fmt.Fprintf(w, "Repo\t%s, branch %s\n", st.Repo, st.Branch)
	fmt.Fprintf(w, "Site\t%s\n", site)
	fmt.Fprintf(w, "App\t%s, on http://127.0.0.1:%d/\n", st.Health, st.Port)
	if st.LiveCommit != "" {
		fmt.Fprintf(w, "Running commit\t%s\n", short(st.LiveCommit))
	}
	if dp := st.Deploy; dp == nil {
		fmt.Fprintf(w, "Last deploy\tnone yet\n")
	} else {
		line := fmt.Sprintf("#%d %s", dp.ID, dp.Status)
		if dp.Status != api.DeploySucceeded {
			line += fmt.Sprintf(" at step %q", dp.Step)
		}
		if dp.Commit != "" {
			line += ", commit " + short(dp.Commit)
		}
		fmt.Fprintf(w, "Last deploy\t%s, started %s\n", line, dp.StartedAt)
	}
	fmt.Fprintf(w, ".env set\t%s\n", orNone(st.EnvSet))
	fmt.Fprintf(w, ".env missing\t%s\n", orNone(st.EnvMissing))
	fmt.Fprintf(w, "Deploy key\t%s\n", st.PublicKey)
	if len(st.Redirects) > 0 {
		fmt.Fprintf(w, "Redirects here\t%s\n", strings.Join(st.Redirects, ", "))
	}
	if st.RemoteDeploy {
		fmt.Fprintf(w, "Remote deploy\ta key may deploy it from outside; see \"berth remote-deploy\"\n")
	}
	w.Flush()
	if dp := st.Deploy; dp != nil && dp.Status == api.DeployFailed {
		fmt.Printf("\nThe last deploy failed:\n%s\n", indent(sanitize(dp.Error)))
		if dp.Log != "" {
			fmt.Printf("\nLast lines of its log:\n%s\n", indent(sanitize(dp.Log)))
		}
	}
	return nil
}

func cmdLogs(args []string) error {
	if len(args) != 1 {
		return usageError("berth logs <url or owner/repo>")
	}
	d, err := resolve(args[0])
	if err != nil {
		return err
	}
	r, err := client.Call[api.LogsResponse](api.Logs, api.Target{Hostname: d.Hostname})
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
	r, err := listDeployments()
	if err != nil {
		return err
	}
	if len(r.Deployments) == 0 {
		fmt.Println("No deployments yet. Add one with \"sudo berth deploy <owner/repo>\".")
		return nil
	}
	return printList(os.Stdout, r.Deployments)
}

// printList writes every URL this server answers for: each deployment, and
// under it the hostnames that redirect to it.
func printList(out io.Writer, deployments []api.Deployment) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "URL\tREPO\tBRANCH\tCOMMIT\tAPP\tLAST DEPLOY")
	for _, d := range deployments {
		commit := short(d.LiveCommit)
		if commit == "" {
			commit = "-"
		}
		fmt.Fprintf(w, "https://%s\t%s\t%s\t%s\t%s\t%s\n", d.Hostname, d.Repo, d.Branch, commit, d.Health, lastDeployed(d))
		for _, r := range d.Redirects {
			// The text is not a cell of the table, so it does not widen
			// the REPO column.
			fmt.Fprintf(w, "https://%s\tredirects to %s\n", r, d.Hostname)
		}
	}
	return w.Flush()
}

func cmdRemove(args []string) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usageError("berth remove <url or owner/repo>")
	}
	d, err := resolve(args[0])
	if err != nil {
		return err
	}
	fmt.Printf(`This deletes everything that belongs to https://%s:

  - the running app, its containers and images
  - its Docker volumes and ALL DATA in them, such as its database
  - its .env with all secrets
  - its site config, certificate, checkout and deploy key
  - the remote-deploy keys that may deploy it from outside
%s
None of this can be brought back. Type the URL to confirm: `, d.Hostname, redirectsLost(d.Redirects))
	line, _ := stdin.ReadString('\n')
	if ids.URLHost(line) != d.Hostname {
		return errors.New("not confirmed; nothing was removed")
	}
	if _, err := client.Call[struct{}](api.Remove, api.Target{Hostname: d.Hostname}); err != nil {
		return err
	}
	fmt.Printf("Removed %s and its data.\nIf its deploy key is still listed at %s, it can be deleted there.\n", d.Hostname, d.KeysURL)
	return nil
}

// redirectsLost is the line of the remove warning about redirects.
func redirectsLost(redirects []string) string {
	if len(redirects) == 0 {
		return ""
	}
	return "  - the redirects from " + strings.Join(redirects, ", ") + "\n"
}

func cmdRedirect(args []string) error {
	const use = "berth redirect\n       berth redirect add <url> <hostname that will redirect to it>\n       berth redirect remove <url> <hostname>"
	list, err := listDeployments()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		n := 0
		for _, d := range list.Deployments {
			for _, r := range d.Redirects {
				fmt.Fprintf(w, "%s\tredirects to\thttps://%s\n", r, d.Hostname)
				n++
			}
		}
		if n == 0 {
			fmt.Println("No hostname redirects to a deployment yet. Add one with: sudo berth redirect add <url> <hostname>")
			return nil
		}
		return w.Flush()
	}
	if len(args) != 3 || (args[0] != "add" && args[0] != "remove") {
		return usageError(use)
	}
	url, name := ids.URLHost(args[1]), ids.URLHost(args[2])
	d := find(list.Deployments, url)
	if d == nil {
		// The likely mistake: "redirect add A B" read as "from A to B".
		if find(list.Deployments, name) != nil {
			return fmt.Errorf("the deployment comes first, then the hostname that redirects to it: sudo berth redirect %s %s %s", args[0], name, url)
		}
		return fmt.Errorf("there is no deployment at %s; see \"berth list\"", url)
	}
	req := api.RedirectRequest{Hostname: url}
	if args[0] == "add" {
		req.Add = name
		if d.SiteLive {
			fmt.Printf("Asking Let's Encrypt for a certificate that also names %s. This can take a minute.\n", name)
		}
	} else {
		req.Remove = name
		if d.SiteLive {
			fmt.Printf("Asking Let's Encrypt for a certificate without %s. This can take a minute.\n", name)
		}
	}
	r, err := client.Call[api.RedirectResponse](api.Redirect, req)
	if err != nil {
		return err
	}
	switch {
	case args[0] == "remove":
		fmt.Printf("%s no longer redirects to https://%s.\n", name, url)
	case r.Live:
		fmt.Printf("https://%s now redirects to https://%s.\n", name, url)
	default:
		fmt.Printf("Saved. %s will redirect to https://%s once that is deployed and has its certificate.\nMake sure the DNS record of %s points to this server before you deploy.\n", name, url, name)
	}
	return nil
}

func cmdConfig(args []string) error {
	const use = "berth config\n       berth config set default_domain <domain>\n       berth config set allowed_owners <owner,owner>"
	var req api.ConfigRequest
	switch {
	case len(args) == 0:
	case len(args) == 3 && args[0] == "set":
		req = api.ConfigRequest{Key: args[1], Value: args[2]}
	default:
		return usageError(use)
	}
	r, err := client.Call[api.ConfigResponse](api.Config, req)
	if err != nil {
		return err
	}
	domain := r.DefaultDomain
	if domain == "" {
		domain = "(none)"
	}
	owners := "(none: an agent cannot add deployments)"
	if len(r.AllowedOwners) > 0 {
		owners = strings.Join(r.AllowedOwners, ", ")
	}
	fmt.Printf("default_domain  %s\nallowed_owners  %s\n", domain, owners)
	return nil
}

func cmdMcpKey(args []string) error {
	const use = "berth mcp-key\n       berth mcp-key add '<public key>'\n       berth mcp-key remove <number>"
	var req api.McpKeyRequest
	switch {
	case len(args) == 0:
	case len(args) >= 2 && args[0] == "add":
		// The key is three words; accept it quoted or not.
		req.Add = strings.Join(args[1:], " ")
	case len(args) == 2 && args[0] == "remove":
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 {
			return usageError(use)
		}
		req.Remove = n
	default:
		return usageError(use)
	}
	r, err := client.Call[api.McpKeyResponse](api.McpKey, req)
	if err != nil {
		return err
	}
	if len(r.Keys) == 0 {
		fmt.Println("No SSH key may connect as an agent yet. Add one with: sudo berth mcp-key add '<public key>'")
		return nil
	}
	fmt.Println("SSH keys that may start the MCP server, and nothing else:")
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for i, k := range r.Keys {
		fmt.Fprintf(w, "  %d)\t%s\t%s\t%s\n", i+1, k.Type, k.Fingerprint, k.Comment)
	}
	return w.Flush()
}

func cmdRemoteDeploy(args []string) error {
	const use = "berth remote-deploy\n       berth remote-deploy add <url> '<public key>'\n       berth remote-deploy remove <number>"
	var req api.RemoteDeployRequest
	switch {
	case len(args) == 0:
	case len(args) == 2 && args[0] == "run":
		// Started by SSH for a remote-deploy key, not typed by a person.
		return remoteRun(args[1])
	case len(args) >= 3 && args[0] == "add":
		// The key is three words; accept it quoted or not.
		req.Hostname, req.Add = ids.URLHost(args[1]), strings.Join(args[2:], " ")
	case len(args) == 2 && args[0] == "remove":
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 {
			return usageError(use)
		}
		req.Remove = n
	default:
		return usageError(use)
	}
	r, err := client.Call[api.RemoteDeployResponse](api.RemoteDeploy, req)
	if err != nil {
		return err
	}
	if len(r.Keys) == 0 {
		fmt.Println("No SSH key may deploy from outside yet. Add one with: sudo berth remote-deploy add <url> '<public key>'")
		return nil
	}
	fmt.Println("SSH keys that may each deploy one deployment, and nothing else:")
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for i, k := range r.Keys {
		fmt.Fprintf(w, "  %d)\t%s\t%s\t%s\t%s\n", i+1, k.Hostname, k.Type, k.Fingerprint, k.Comment)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if req.Add != "" {
		fmt.Print(workflowHelp(req.Hostname))
	}
	return nil
}

// workflowHelp says how a GitHub workflow uses a remote-deploy key that was
// just added, with the workflow file filled in for this server.
func workflowHelp(hostname string) string {
	branch := "<the deployment's branch>"
	if st, err := client.Call[api.StatusResponse](api.Status, api.Target{Hostname: hostname}); err == nil {
		branch = st.Branch
	}
	address := "<this server's address>"
	if public := config.PublicAddresses(); len(public) > 0 {
		address = public[0]
	}
	return fmt.Sprintf(`
To deploy %[1]s whenever its branch is pushed, store the private key as the
secret BERTH_DEPLOY_KEY of its repo, then add this file to the repo as
.github/workflows/deploy.yml:

%[2]s

BERTH_HOST_KEY is this server's public host key, so that the workflow talks
to this server only. If you reach the server at another address or name than
%[3]s, put that after "berth-deploy@".

The key deploys %[1]s from the branch it already has, whatever the workflow
asks for. Agents are told that a workflow deploys it, and leave it alone.
`, hostname, indent(guides.Workflow(hostname, branch, hostKey(config.SSHHostKey), address)), address)
}

// hostKey reads the type and the key from a public host key file. A
// workflow is given both, so that it accepts this server and no other.
func hostKey(path string) string {
	data, err := os.ReadFile(path)
	if fields := strings.Fields(string(data)); err == nil && len(fields) >= 2 && fields[0] == "ssh-ed25519" {
		return fields[0] + " " + fields[1]
	}
	return `<the ssh-ed25519 line that "ssh-keygen -F <address>" prints on your dev machine, without its first word>`
}

// remoteRun deploys the one deployment of a remote-deploy key and follows
// it to the end. Its output usually ends up in a workflow log, which
// everyone can read for a public repo. So it prints the steps and the
// result, but never the deploy log, which holds build output.
func remoteRun(hostname string) error {
	started, err := client.Call[api.DeployResponse](api.Deploy, api.Target{Hostname: hostname})
	if err != nil {
		return err
	}
	fmt.Printf("Deploying %s\n", sanitize(hostname))
	st, err := follow(hostname, started.DeployID)
	if err != nil {
		return err
	}
	d := st.Deploy
	if d.Status == api.DeploySucceeded {
		fmt.Printf("  Live at https://%s\n", st.Hostname)
		return nil
	}
	fmt.Fprintf(os.Stderr, "\nThe deploy failed at step %q:\n%s\n", d.Step, indent(sanitize(d.Error)))
	if len(d.Missing) > 0 {
		fmt.Fprintf(os.Stderr, "\nSet them on the server with \"sudo berth env %s %s\", then deploy again.\n", st.Hostname, strings.Join(d.Missing, " "))
	} else {
		fmt.Fprintf(os.Stderr, "\nThe log is on the server: sudo berth status %s\n", st.Hostname)
	}
	return errSilent{}
}
