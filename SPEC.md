# Berth: version 1 spec

Dec 27, 2026

## Scope

Version 1 of Berth is a single Go program that deploys trusted Docker Compose projects from git to one server, each on its own HTTPS subdomain. An agent runs it through MCP over WireGuard.

| Area | In version 1 | Left out |
| --- | --- | --- |
| Projects | Trusted Node and SQLite projects with a Compose file | Other people’s code, MariaDB projects |
| Interface | Command line and MCP | Admin web UI |
| DNS | One wildcard record per domain, created by hand | DigitalOcean API calls |
| Certificates | One Let’s Encrypt certificate per project | Wildcard certificate |
| Deploys | A few seconds of downtime | Zero downtime, rollback |
| Servers | One | Several servers sharing a domain |
| Backups | Handled by the existing daily server backup | Backups before each deploy |

To undo a bad release, revert the commit in git and deploy again. That does not undo database changes.

## Architecture

One Go binary runs on Ubuntu 24.04 or newer as two systemd services, so the part that receives requests has no root access.

Only the worker has root, and the agent never talks to it directly.

```mermaid
flowchart LR
  agent["Claude Code<br/>Your dev machine"]
  git["Git host<br/>Read-only deploy keys"]
  visitors["Visitors<br/>Public internet"]
  subgraph server["Your server"]
    mcp["MCP server<br/>Unprivileged, VPN only"]
    worker["Worker<br/>Root, fixed actions only"]
    nginx["nginx<br/>One config per project"]
    apps["Project containers<br/>Ports on 127.0.0.1 only"]
  end
  agent -->|WireGuard| mcp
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
| `<projects_dir>/<name>/repo` | Checked-out code | `<name>-deploy` |
| `<projects_dir>/<name>/repo/.env` | Port, Compose project name and secrets | Root only |
| `<projects_dir>/<name>/.ssh` | Deploy key | `<name>-deploy` |
| `/etc/nginx/conf.d/berth-<name>.conf` | Site config | Root |
| `/var/lib/berth/state.db` | Projects, ports, deploys and audit log | Root |

`projects_dir` is set in `/etc/berth/config.toml` and defaults to `/srv/berth`. Changing it affects only new projects; each existing project keeps the path saved in the state database.

Every checkout folder is called `repo`, and Compose names containers and volumes after the folder. The tool therefore sets `COMPOSE_PROJECT_NAME=<name>` in each `.env`, so projects never share containers or data.

`<projects_dir>/<name>` is also the home directory of `<name>-deploy`, so everything for a project sits in one place. The checkout stays in its own subfolder to keep the deploy key out of git and Docker builds.

nginx configs stay in `/etc/nginx`. nginx loads them with root privileges, so they don’t belong in a folder owned by a less privileged user. The tool can regenerate them at any time from its state database.

The Go dependencies stay few: the official MCP Go SDK and a SQLite driver that needs no C compiler.

## Repo rules

Every repo has a `compose.yml` that follows this pattern:

```yaml
services:
  app:
    build: .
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

The agent gets seven tools. It can set secrets but never read them, and adding domains or removing projects is only possible on the server’s command line. Every command starts with `berth`.

| Action | Command | MCP tool | Result |
| --- | --- | --- | --- |
| Add a domain | `berth domain add <domain>` | None | Whether its wildcard record points to this server |
| Read a Docker guide | `berth guide <stack>` | `get_guide` | Guide text and template files |
| Check a repo locally | `berth check .` | None | Any broken repo rules |
| Add a project | `berth create <name> <repo> <hostname>` | `create_project` | Public deploy key and assigned port |
| Set secrets | `berth env <name>` | `set_env` | Saves or generates values; returns only their names |
| Deploy or redeploy | `berth deploy <name>` | `deploy` | Terminal: live progress. MCP: a deploy ID, straight away |
| Check progress | `berth status <name>` | `status` | Current step, commit, health, set and missing `.env` names |
| Read logs | `berth logs <name>` | `logs` | Last 200 lines, secrets masked |
| List projects | `berth list` | `list_projects` | Name, URL, commit and health, plus registered domains |
| Remove a project | `berth remove <name>` | None | Stops the app and removes its site; keeps volumes |

`deploy` returns immediately over MCP because a build can outlast an MCP request. The agent then polls `status` until the deploy succeeds or fails.

In a terminal, `berth deploy` asks for any missing `.env` values without showing them, continues, and prints progress until the deploy finishes. It exits with an error if the deploy fails. Without a terminal to ask in, it stops and lists the missing names.

Inputs are strict:

- **Name:** 2–24 lowercase letters, digits or hyphens, starting with a letter. This keeps `<name>-deploy` within Linux’s 32-character limit.
- **Hostname:** the full address, such as `troopers.spacequests.io`. It must be a registered domain or one level below it, and not already in use.
- **Repo:** an SSH address on GitHub.

## How it works

### Add a domain

One server can host projects on any number of domains.

1. Create a wildcard record, such as `*.spacequests.io`, that points to the server. To use the bare domain too, give it its own record.
2. Run `berth domain add spacequests.io`. The tool looks up a random subdomain to confirm that the wildcard works.

Projects can only use registered domains, so the agent cannot deploy to a mistyped or unknown one.

### Create a project

1. Validate the name, repo and hostname, and check that the hostname resolves to this server.
2. Create the system user `<name>-deploy`, with the project folder as its home, no login and no Docker access.
3. Generate a deploy key for this repo and reserve a port between 20000 and 20999.
4. Return the public key. Claude Code adds it to the repo as read-only with `gh repo deploy-key add`, using the GitHub login on the dev machine. The server never holds a GitHub token.

### Deploy

Only one deploy runs per project at a time.

1. Fetch the main branch as `<name>-deploy`, cloning it the first time, and record the commit.
2. Set `APP_PORT` and `COMPOSE_PROJECT_NAME` in `.env`, then run the repo checks. If values are missing, ask for them in a terminal; otherwise stop and list the names.
3. Build the images. If this fails, the old version keeps running.
4. Run `docker compose up -d --remove-orphans`.
5. Request the app’s home page for up to 60 seconds. Any response below 500 passes.
6. On the first successful deploy, set up the site as described below.
7. Save the result and clean up dangling images and build cache older than 7 days.

If step 5 fails, the new version stays in place, because version 1 has no rollback. The deploy is marked failed and `status` includes the last log lines.

### Set up the site

1. Write an HTTP-only nginx config that serves just the Let’s Encrypt challenge.
2. Request the certificate with Certbot.
3. Write the HTTPS config, which forwards traffic to `127.0.0.1:<APP_PORT>` and redirects HTTP to HTTPS. It supports WebSockets and uploads up to 50 MB.

Every config change runs `nginx -t` before a reload. If the test fails, the previous file is restored. A failed certificate request is not retried automatically, because Let’s Encrypt limits failed attempts.

Certbot’s timer renews certificates and reloads nginx afterwards.

### Server restart

systemd starts WireGuard, Docker, nginx and the tool. Docker’s restart policy brings back the apps, so sites return even if the tool is broken. The worker marks any interrupted deploy as failed.

## Security rules

The main accepted risk is that anyone who can push to a project’s main branch can gain root on the server at the next deploy. Git accounts therefore need two-factor login, and main branches need protection.

- **Network:** the provider’s firewall allows only TCP 80 and 443 and the WireGuard UDP port. SSH and MCP are reachable only over WireGuard.
- **Access:** MCP also requires a token, stored hashed on the server. The VPN is not the only lock.
- **Privileges:** the MCP server runs unprivileged and can only send the worker the fixed actions listed above.
- **Commands:** the worker starts `git`, `docker`, `nginx` and `certbot` with separate arguments, never through a shell.
- **Git:** deploy keys are read-only and unique to each repo. GitHub’s SSH host key is pinned during setup.
- **Secrets:** `.env` is readable only by root. MCP and the later admin UI can set values and show which are set, but never return them. The tool can also generate random secrets itself. Any value of 8 or more characters is masked in logs.
- **Unknown subdomains:** nginx drops requests for names without a project, since the wildcard sends them all here.
- **Approval:** Claude Code is set to ask before `create_project` and `deploy`.
- **Audit:** every action is recorded with its time, source and result.

If WireGuard breaks, the provider’s web console is the way back in. Test it before closing public SSH.

## Install and update

One script, `install.sh`, both installs and updates the tool. It stays short and hands over to `berth setup`, which is part of the Go program and easier to test.

The GitHub repo and npm package are public, so servers and dev machines can download releases without a token.

The script:

1. Checks for root and Ubuntu 24.04 or newer.
2. Installs whatever is missing from Docker, nginx, Certbot, Git and WireGuard.
3. Downloads the `berth` binary for the server’s processor and verifies its checksum.
4. Runs `berth setup`.

`berth setup`:

1. Asks for a Let’s Encrypt email and the first domain.
2. Uses the existing WireGuard interface, or creates one along with a config for the first dev machine.
3. Creates the `berth` user, folders, config file and systemd services, and pins GitHub’s SSH host key.
4. Starts the services and prints the command that connects Claude Code. The access token is shown only once.

Running the script again updates the binary and restarts the tool. Config, projects and running apps are left alone. If the new version doesn’t start, the script restores the previous one.

The script never changes SSH, firewall rules or existing nginx sites. It lists the firewall changes to make by hand, because an automatic mistake there could lock you out.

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
2. **nginx and certificates:** the same app, live on its HTTPS subdomain.
3. **Data:** the SQLite database survives a redeploy and a reboot.
4. **MCP:** Claude Code creates and deploys a project over WireGuard.
5. **Docker guide and npm:** publish the npm package, then have Claude Code package, check and deploy a project that has no Docker files.
6. **README:** written last, from the finished tool. It opens with what Berth is for and the warning to deploy only code you trust, then covers installing, a first deploy, redeploying, all commands, updating and fixing common problems.

The MIT license is in the repo from the first commit. Until stage 6, the README is a short note saying that Berth is unfinished and only safe with trusted code.

Version 1 is done when all of these pass:

- [ ] The install script works on a clean Ubuntu 24.04 server
- [ ] Running it again updates the tool without interrupting running apps
- [ ] Projects on two different domains work on one server
- [ ] A new project goes from repo to HTTPS using only the documented steps
- [ ] A failed build leaves the old version running
- [ ] A Compose file with a public port is refused
- [ ] A broken nginx config doesn’t affect other sites
- [ ] All sites come back after a reboot, including with the tool disabled
- [ ] From outside the VPN, only ports 80, 443 and WireGuard respond
- [ ] A secret printed by an app appears masked in `logs`
- [ ] A SQLite project starts correctly from a restored daily backup
- [ ] Two projects on one server keep separate containers and volumes
- [ ] A first deploy in a terminal asks for missing values and finishes in one run
- [ ] The npm package runs `berth check .` on macOS and Linux
- [ ] Following only the README takes a clean server to a first live project
