# Berth: version 1 spec

Dec 28, 2026

## Scope

Version 1 of Berth is a single Go program that deploys trusted Docker Compose projects from git to one server, each at its own HTTPS URL. An agent runs it through MCP over SSH. A GitHub workflow can deploy a deployment whenever its branch is pushed.

A repo can have several deployments, such as production and dev. Each one is identified by its URL and has its own branch, data, secrets, port and deploy key.

| Area | In version 1 | Left out |
| --- | --- | --- |
| Projects | Trusted Node and SQLite projects with a Compose file | Other people’s code, MariaDB projects |
| Interface | Command line and MCP | Admin web UI |
| Access | SSH, with a key that can only start the MCP server, or a key that can only deploy one deployment | A VPN such as WireGuard, webhooks |
| URLs | One hostname per deployment, on any domain; further hostnames can redirect to it, such as the domain without `www` | An app served at several hostnames |
| DNS | Records created by hand; one wildcard record can cover all subdomains | DNS API calls |
| Certificates | One Let’s Encrypt certificate per deployment, which also names its redirects | Wildcard certificates |
| Deploys | A few seconds of downtime | Zero downtime, rollback |
| Servers | One | Several servers managed together |
| Backups | Handled by the existing daily server backup | Backups before each deploy |

To undo a bad release, revert the commit in git and deploy again. That does not undo database changes.

## Architecture

One Go binary runs on Ubuntu 24.04 or newer. Its worker is a systemd service. The MCP server is a separate process that SSH starts for each session as an unprivileged user, so the part that receives requests has no root access.

Only the worker has root, and the agent never talks to it directly.

```mermaid
flowchart LR
  agent["Claude Code<br/>Your dev machine"]
  git["Git host<br/>Read-only deploy keys"]
  visitors["Visitors<br/>Public internet"]
  subgraph server["Your server"]
    mcp["MCP server<br/>Unprivileged, started by SSH"]
    worker["Worker<br/>Root, fixed actions only"]
    nginx["nginx<br/>One config per deployment"]
    apps["Project containers<br/>Ports on 127.0.0.1 only"]
  end
  agent -->|SSH| mcp
  mcp -->|socket| worker
  worker -->|pulls code| git
  worker -->|writes config, reloads| nginx
  worker -->|builds, starts| apps
  visitors -->|HTTPS| nginx
  nginx --> apps
```

The worker accepts requests only through a local Unix socket. The command line uses the same socket, so both routes follow the same rules.

| Path on the server | Contents | Access |
| --- | --- | --- |
| `/srv/berth/<hostname>/repo` | Checked-out code | `berth-git` |
| `/srv/berth/<hostname>/repo/.env` | Port, Compose project name and secrets | Root only |
| `/srv/berth/<hostname>/env.deployed` | The secrets as the running app got them, for masking logs | Root only |
| `/srv/berth/<hostname>/deploy_key` | Deploy key | `berth-git` |
| `/etc/nginx/conf.d/berth-<hostname>.conf` | Site config | Root |
| `/var/lib/berth/state.json` | Deployments, ports, each one’s last deploy and the two settings | Root only |
| `/var/lib/berth/audit.log` | One line per action | Root only |

Each deployment’s folder is named after its hostname, such as `/srv/berth/isdf.spacequests.io`. The checkout has its own subfolder to keep the deploy key out of git and Docker builds.

Berth uses three system users, however many deployments there are. None of them can use Docker.

- **`berth-mcp`** runs the MCP server and has no access to the deployment folders. It can log in over SSH, but only with keys that are restricted to starting the MCP server.
- **`berth-deploy`** starts a deploy when a remote-deploy key connects, for example from a GitHub workflow. It has no access to the deployment folders either. It can log in over SSH, but only with keys that are each restricted to deploying one deployment.
- **`berth-git`** fetches code and owns the checkouts, so `git` never runs as root. It cannot log in.

Berth has no config file. Its two settings are kept in `state.json` and changed with `berth config set`, on the server’s command line only:

| Setting | At first | Effect |
| --- | --- | --- |
| `default_domain` | Empty | The URL suggested for new deployments |
| `allowed_owners` | Empty | The GitHub users and organizations whose repos an agent may add deployments for. While it is empty, an agent can add none |

The deployment folders are always in `/srv/berth`; to keep them on another disk, mount it there.

Every checkout folder is called `repo`, and Compose names containers and volumes after the folder. Berth therefore sets a unique `COMPOSE_PROJECT_NAME` in each `.env`, made from the hostname, such as `isdf-spacequests-io`. If that name is taken, it adds a number.

A deployment’s data therefore belongs to its URL. A deployment at a new URL starts with empty volumes.

nginx configs stay in `/etc/nginx`. nginx loads them with root privileges, so they don’t belong in a folder owned by a less privileged user. The tool can regenerate them at any time from its state file.

The only direct Go dependency is the official MCP Go SDK, and only the Linux binary contains it. State is a JSON file, because the data is small and only the worker writes it.

## Repo rules

Every repo has a `compose.yml` that follows this pattern:

```yaml
services:
  app:
    build: .
    init: true
    restart: unless-stopped
    ports:
      - "127.0.0.1:${APP_PORT}:3000"
    env_file: .env
    volumes:
      - data:/app/data
volumes:
  data:
```

The worker reads the resolved file with `docker compose config --format json` and refuses to deploy if any of these checks fail:

- Every published port is bound to `127.0.0.1`. Docker bypasses UFW, so a plain `3306:3306` would put a database on the internet.
- Exactly one published port uses `APP_PORT`.
- No service uses `network_mode: host`, which would bypass the port check.
- Every long-running service has `restart: unless-stopped` or `always`.
- `.env` is not committed to git, and `.dockerignore` lists it so secrets stay out of images.
- Every name in `.env.example` has a value on the server.

Persistent data belongs in named volumes, never in the checked-out repo. If a project has no Docker files yet, Claude Code writes them on the dev machine from the Docker guide and tests them there before the first deploy.

## Docker guides

The tool’s own repo holds the opinions on how projects are packaged. They are built into the Go binary and served over MCP, so the advice always matches the server’s checks.

```
guides/
  general.md
  node-sqlite/
    guide.md
    Dockerfile
    compose.yml
    dockerignore
```

- **Guides are advice.** Claude Code fetches one with `get_guide`, adapts it and commits the result to the project’s repo. It can depart from a guide when a project needs it.
- **Repo rules are enforced.** They live in the Go code and cannot be bypassed. `berth check .` runs them on the dev machine before a push.
- **Templates are versioned.** Each generated Dockerfile starts with a comment such as `# berth: node-sqlite v1`, which shows which projects use an old template.

Version 1 ships one guide, `node-sqlite`, for a Vite front end with a Node backend. It keeps the database in `/app/data` on a named volume and runs the app as a non-root user.

## Commands and MCP tools

One command, `berth deploy`, handles both the first deploy and every update. The agent gets seven tools; it can set secrets but never read them, and it cannot remove deployments.

An agent is held to two limits that the command line does not have, because root there can do anything anyway:

- `create_deployment` only accepts repos of the owners in `allowed_owners`. Berth runs what a repo’s `compose.yml` says as root, so without this limit the holder of an agent key could deploy a repo of their own.
- `set_env` only accepts names that the repo’s `.env.example` lists. Other names can be instructions to the app or to Compose, such as `NODE_OPTIONS` or `COMPOSE_PROFILES`.

| Action | Command | MCP tool | Result |
| --- | --- | --- | --- |
| Add a deployment | `berth deploy <owner/repo>` | `create_deployment` | Public deploy key |
| Deploy or redeploy | `berth deploy <owner/repo>` | `deploy` | Terminal: live progress. MCP: a deploy ID, straight away |
| Set secrets | `berth env <target>` | `set_env` | Saves or generates values; returns only their names |
| Check progress | `berth status <target>` | `status` | Current step, commit, health, set and missing `.env` names |
| Read logs | `berth logs <target>` | `logs` | Last 200 lines, secrets masked |
| List deployments | `berth list` | `list_deployments` | Repo, URL, branch, commit and health |
| Remove a deployment | `berth remove <target>` | None | After a warning, deletes the app, its site and certificate, its data and its secrets |
| Set the default domain | `berth config set default_domain <domain>` | None | The settings |
| Say whose repos an agent may add | `berth config set allowed_owners <owner,owner>` | None | The settings |
| Allow an agent’s SSH key | `berth mcp-key add <public key>` | None | The keys that may start the MCP server |
| Redirect another hostname to a deployment | `berth redirect add <url> <hostname>` | None | The hostname answers with a redirect to the deployment’s URL |
| Let a workflow deploy one deployment | `berth remote-deploy add <url> <public key>` | None | The keys that may deploy from outside, and the step to add to a workflow |
| Read a Docker guide | `berth guide <stack>` | `get_guide` | Guide text and template files |
| Check a repo locally | `berth check .` | None | Any broken repo rules |

`<target>` is a URL or a repo. If a repo has several deployments, Berth asks which one.

### In a terminal

The first deploy asks for everything it needs:

```
> sudo berth deploy receter/isdf
  URL (isdf.spacequests.io):
  Branch (main):
  Add this read-only deploy key to GitHub, then press Enter:
    ssh-ed25519 AAAA...
    https://github.com/receter/isdf/settings/keys
  SESSION_SECRET (Enter to generate):
  Live at https://isdf.spacequests.io
```

After that, Berth lists the existing deployments and asks for a number. There is no default, so pressing Enter by habit cannot update production:

```
> sudo berth deploy receter/isdf
  1) isdf.spacequests.io       main   deployed 2 days ago
  2) isdf-dev.spacequests.io   dev    deployed 1 hour ago
  3) new deployment
  Number:
```

- The suggested URL is the repo name on the default domain. There is no suggestion if no default domain is set or that URL is already in use.
- `--url` and `--branch` skip those questions.
- Secrets are not shown while they are typed.
- The command exits with an error if the deploy fails.

### Without a terminal

Scripts must pass `--url`, and it must belong to an existing deployment, so a typo cannot create a new one. If `.env` values are missing, the deploy stops and lists their names.

### From a GitHub workflow

A workflow deploys a deployment by logging in over SSH as `berth-deploy`, with a remote-deploy key. `berth remote-deploy add <url> <public key>` allows such a key for one deployment, and `berth remote-deploy` lists them.

- The key starts one fixed command, whatever the workflow asks for: a deploy of that deployment from the branch it already has. The workflow passes nothing in, so it cannot choose a repo, a branch or a URL.
- The connection prints each step and the result, and ends with an error if the deploy fails. It never prints the deploy log, because workflow logs of a public repo are public. The log stays on the server.
- One key serves one deployment. Removing a deployment removes its keys.
- The workflow checks the server’s host key, which is written in the workflow file: it is public. `berth remote-deploy add` prints the whole file, with the host key and the deployment’s branch filled in.
- The guide, the README and that command show the same workflow file, so that every project gets the same one. A test keeps them identical.

### Redirects

A deployment has one URL. Other hostnames can redirect to it, so that `example.com` leads to `www.example.com`, or an old domain to a new one. The app is never served at a second hostname.

`berth redirect add <url> <hostname>` adds one, `berth redirect remove <url> <hostname>` takes one away, and `berth redirect` lists them. `berth list` shows them under their deployment, so it lists every URL the server answers for. The deployment’s URL comes first, then the hostname that redirects to it. A `www` hostname is treated like any other.

- A redirect answers every request with a 301 to the same path at the deployment’s URL, over HTTPS.
- A hostname can be the URL of one deployment or a redirect of one deployment, never both and never twice.
- The redirects are named in the deployment’s certificate, so adding or removing one requests the certificate again. A hostname that Let’s Encrypt cannot reach is not added, and the site stays as it was.
- For a deployment without a certificate yet, a redirect is only saved. The next deploy sets it up with the site.
- Only the command line changes redirects. An agent sees them in `status` and `list_deployments`.

### Over MCP

Every tool that acts on a deployment requires its URL, so the agent never guesses between dev and production. Adding a deployment is a separate tool because Claude Code has to add the key to GitHub before the first deploy.

Secrets come after the first `deploy` call. That deploy fetches the code and, if names from `.env.example` have no value, stops and lists them. Only then does the server know which names `set_env` may set.

`deploy` returns immediately because a build can outlast an MCP request. The agent then polls `status` until the deploy succeeds or fails.

A deployment with a remote-deploy key is shown to the agent as deployed by a workflow. Asked to deploy it, the agent tells the user that a push deploys it. The `deploy` tool starts nothing for such a deployment unless it is called with `by_hand`, which the agent sets only after the user has asked for a deploy by hand. The general guide tells the agent how to set up a workflow, step by step and with fixed names; the one step on the server needs sudo, so the user runs it.

The general guide also tells the agent how to bring data from an old server into a deployment’s volume. Those commands need sudo on the server too, so the agent prepares them and the user runs them. The README shows the same commands, and a test keeps them identical.

### Input rules

- **Repo:** `owner/name` on GitHub.
- **URL:** a full hostname of lowercase letters, digits, hyphens and dots, not used by another deployment, as its URL or as a redirect. At most 46 characters, because nginx with Ubuntu’s settings takes no longer hostnames. A redirect follows the same rules. Underscores are refused because Let’s Encrypt does not issue certificates for them; Berth suggests a hyphen instead.
- **Branch:** must exist in the repo. It is saved with the deployment and not asked again.

## How it works

### Add a deployment

1. Validate the repo and URL, and check that the URL is free: no deployed deployment uses it, no deployment redirects it, and the server holds no certificate for it from an older setup. For an agent, also check that the repo’s owner is in `allowed_owners`.
2. Create the folder, generate a deploy key for this deployment, and reserve a port between 20000 and 20999.
3. Show the public key. In a terminal, a person adds it to GitHub. Over MCP, Claude Code adds it with `gh repo deploy-key add`, using the GitHub login on the dev machine. The server never holds a GitHub token.
4. Before the first fetch, test that the key works and the branch exists.

If this is interrupted, the deployment stays in the list as “not deployed yet” and can be continued later. Until its first deploy, its branch can still be changed.

### Deploy

Only one deploy runs per deployment at a time.

1. Fetch the deployment’s branch as `berth-git`, cloning it the first time, and record the commit.
2. Set `APP_PORT` and `COMPOSE_PROJECT_NAME` in `.env`, then run the repo checks. If values are missing, ask for them in a terminal; otherwise stop and list the names.
3. Build the images. If this fails, the old version keeps running.
4. Run `docker compose up -d --remove-orphans`.
5. Request the app’s home page for up to 60 seconds. Any response below 500 passes.
6. If the site isn’t live yet, set it up as described below.
7. Save the result and clean up dangling images and build cache older than 7 days.

If step 5 fails, the new version stays in place, because version 1 has no rollback. The deploy is marked failed and `status` includes the last log lines.

### Set up the site

The certificate names the URL and the deployment’s redirects. These steps run when no certificate exists, and again when the certificate does not name exactly those hostnames.

1. Write an HTTP-only nginx config that serves just the Let’s Encrypt challenge folder. If the site is already live, it stays live, and only the new hostnames get this config.
2. Ask Let’s Encrypt’s staging server for a test certificate, with Certbot’s dry run. It checks the hostnames from the internet exactly as the real request will, but a failure there does not count against the limits.
3. If that fails, stop without requesting a certificate. The app keeps running, and the deploy fails with the server’s IP address and the command to run again.
4. If it works, request the real certificate with Certbot.
5. Write the HTTPS config, which forwards traffic to `127.0.0.1:<APP_PORT>` and redirects HTTP to HTTPS. It supports WebSockets and uploads up to 50 MB. Each redirect answers on both ports with a 301 to the URL.

The dry run catches wrong DNS, a closed port 80 in the firewall and a stray IPv6 record, and it also works behind a proxy such as Cloudflare. Any domain works without registering it in Berth, as long as its DNS points to the server.

Every config change runs `nginx -t` before a reload. If the test fails, the previous file is restored. A failed certificate request is not retried automatically, because Let’s Encrypt limits failed attempts.

Certbot’s timer renews certificates and reloads nginx afterwards. Berth keeps no contact address for Let’s Encrypt, which no longer sends expiry warnings.

### Remove a deployment

`berth remove` deletes everything that belongs to a deployment: its containers and images, its volumes with their data, `.env`, the checkout, the deploy key, its remote-deploy keys, its redirects, the site config and the certificate. It first lists what will be lost and asks for the URL to be typed in. Berth does not touch GitHub, so a deploy key that is still listed there stays until someone deletes it.

### Server restart

systemd starts Docker, nginx and the worker. Docker’s restart policy brings back the apps, so sites return even if the tool is broken. The worker marks any interrupted deploy as failed.

## Security rules

The main accepted risk is that anyone who can push to a deployed branch can gain root on the server at the next deploy. Git accounts therefore need two-factor login, and deployed branches need protection.

An agent key reaches further than one branch: its holder can deploy any branch of any repo of the allowed owners at a new URL. The key is therefore as powerful as push access to all of those repos.

- **Network:** the provider’s firewall allows only TCP 22, 80 and 443. Berth does not manage the firewall.
- **Access:** MCP runs over SSH. Its key is listed for `berth-mcp` with a forced command, so it can start the MCP server and nothing else: no shell and no forwarding. Use a key made for this purpose.
- **Privileges:** the MCP server runs unprivileged and can only send the worker the fixed actions listed above. The worker knows who is on the other end of its socket, and offers `berth-mcp` only those.
- **Remote deploys:** a remote-deploy key is listed for `berth-deploy` with a forced command that names one deployment, so it can deploy that deployment and nothing else: no shell and no forwarding. The worker offers `berth-deploy` only the start of a deploy and its status. With such a key in a workflow, a push to the branch reaches the server without anyone deploying it by hand.
- **Agents:** an agent can add deployments only for the owners in `allowed_owners`, and set only `.env` names that the repo’s `.env.example` lists. Both lists are out of its reach: one is changed with sudo on the server, the other by a push to the repo.
- **Commands:** the worker starts `git`, `docker`, `nginx` and `certbot` with separate arguments, never through a shell.
- **Git:** deploy keys are read-only and unique to each deployment. GitHub’s SSH host key is pinned during setup.
- **Secrets:** `.env` is readable only by root. MCP and the later admin UI can set values and show which are set, but never return them. The tool can also generate random secrets itself. Any value of 8 or more characters is masked in logs.
- **Unknown hostnames:** nginx drops requests for hostnames without a deployment, which a wildcard DNS record would otherwise send here.
- **Approval:** Claude Code is set to ask before `create_deployment` and `deploy`.
- **Audit:** every action is recorded with its time, source and result.

SSH stays reachable from the internet, with password logins switched off. An admin account with sudo is part of setting up the server, not of Berth.

## Install and update

One script, `install.sh`, both installs and updates the tool. It stays short and hands over to `berth setup`, which is part of the Go program and easier to test.

The GitHub repo and npm package are public, so servers and dev machines can download releases without a token.

The script:

1. Checks for root and Ubuntu 24.04 or newer.
2. Installs whatever is missing from Docker, nginx, Certbot and Git. Certbot comes from its snap, the rest from Ubuntu’s packages. If it installs nginx itself, it removes the welcome site that Ubuntu enables with it, so that Berth can drop requests for unknown hostnames.
3. Downloads the `berth` binary for the server’s processor and verifies its checksum.
4. Runs `berth setup`.

`berth setup`:

1. Asks no questions. The default domain is set afterwards with `berth config set`.
2. Creates the `berth-mcp`, `berth-deploy` and `berth-git` users, folders and the worker’s systemd service, and pins GitHub’s SSH host key.
3. Starts the worker and prints how to connect Claude Code: the command that allows an SSH key to use MCP, and the command to run on the dev machine.

Running the script again updates the binary and restarts the tool. It says which version replaces which. Settings, deployments and running apps are left alone. If the new version doesn’t start, the script restores the previous one.

While a deploy is running, `berth setup` changes nothing and the script updates nothing, because restarting the worker would stop that deploy halfway. With `BERTH_VERSION` set, the script installs that release instead of the latest, which is also the way back to an older version.

The script never changes SSH settings, firewall rules or nginx sites that were there before it. It lists the ports the provider’s firewall should allow, to be set by hand, because an automatic mistake there could lock you out.

### On a dev machine

`berth check .` also runs on dev machines, installed from npm:

```
npx @receter/berth check .
```

The npm package contains the same Go program, so there is only one version of the rules. A small main package pulls in the right binary for macOS, Linux or Windows as an optional dependency, with no install scripts.

The check needs Docker Compose on the dev machine. It uses a placeholder port and skips the check for missing `.env` values. The server runs all checks again on every deploy, so an outdated local version cannot let a bad project through.

Commands that manage projects work only on the server. One GitHub Actions release publishes the server binary and the npm packages with the same version number.

## Build order

Each stage ends with something that works on a real server.

1. **Worker and command line:** install on a clean server, then create and deploy a small Node and SQLite app, reachable on its local port.
2. **nginx and certificates:** the same app, live at its HTTPS URL.
3. **Data:** the SQLite database survives a redeploy and a reboot.
4. **MCP:** Claude Code creates and deploys a project over SSH.
5. **Docker guide and npm:** publish the npm package, then have Claude Code package, check and deploy a project that has no Docker files.
6. **README:** written last, from the finished tool. It opens with what Berth is for and the warning to deploy only code you trust, then covers installing, a first deploy, redeploying, all commands, updating and fixing common problems.

The MIT license is in the repo from the first commit. Until stage 6, the README is a short note saying that Berth is unfinished and only safe with trusted code.

Version 1 is done when all of these pass:

- [x] The install script works on a clean Ubuntu 24.04 server
- [x] Running it again updates the tool without interrupting running apps
- [x] Projects on two different domains work on one server
- [x] A new project goes from repo to HTTPS using only the documented steps
- [x] A failed build leaves the old version running
- [x] A Compose file with a public port is refused
- [x] A broken nginx config doesn’t affect other sites
- [x] All sites come back after a reboot, including with the tool disabled
- [x] From outside, only ports 22, 80 and 443 respond
- [x] The MCP key cannot open a shell on the server
- [x] A secret printed by an app appears masked in `logs`
- [ ] A SQLite project starts correctly from a restored daily backup
- [x] Two deployments of the same repo keep separate branches, data, secrets and containers
- [x] A first deploy in a terminal asks for missing values and finishes in one run
- [x] Without working DNS or with port 80 closed, the app runs, no certificate is requested, and deploying again after the fix makes the site live
- [x] Removing a deployment warns first, then deletes its containers, data and certificate
- [x] Without a terminal, a missing or unknown URL is refused
- [x] A second hostname redirects to a deployment over HTTP and HTTPS, with both names in one certificate
- [ ] A redirect for a hostname without DNS is refused, and the site stays as it was
- [ ] The npm package runs `berth check .` on macOS and Linux
- [x] Following only the README takes a clean server to a first live project
