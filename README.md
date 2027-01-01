# Berth

Berth deploys Docker Compose projects from GitHub to a server of your own, and serves each one at its own HTTPS URL. One command on the server, or one request from an agent such as Claude Code, takes a repo from a push to a live site with a certificate.

> **Deploy only code you trust.** Berth builds and runs whatever the repo's `compose.yml` says, as root. Anyone who can push to a deployed branch can take over the server at the next deploy. Protect those branches, and use two-factor login on GitHub.

Berth is made for a handful of your own projects on one server. It is not a platform for running other people's code.

- [Quick start on DigitalOcean](#quick-start-on-digitalocean)
- [What it does](#what-it-does)
- [What you need](#what-you-need)
- [Prepare the server](#prepare-the-server)
- [Install](#install)
- [Prepare a project](#prepare-a-project)
- [First deploy](#first-deploy)
- [Deploy again](#deploy-again)
- [Secrets](#secrets)
- [Deploy with Claude Code](#deploy-with-claude-code)
- [Deploy from a GitHub workflow](#deploy-from-a-github-workflow)
- [Redirect another hostname](#redirect-another-hostname)
- [Bring existing data](#bring-existing-data)
- [Commands](#commands)
- [Update Berth](#update-berth)
- [Where things are](#where-things-are)
- [Fixing common problems](#fixing-common-problems)
- [Limits](#limits)

## Quick start on DigitalOcean

A new droplet can set itself up. You type nothing on the server until the first deploy.

1. Create a Cloud Firewall that allows inbound TCP 22, 80 and 443. [Firewall](#firewall) below has the steps.
2. Create a droplet with Ubuntu 24.04, your SSH key and that firewall. Under "Advanced Options", paste the contents of [scripts/digitalocean-user-data.sh](scripts/digitalocean-user-data.sh) as user data, which DigitalOcean also calls an initialization script.
3. Point a DNS record at the droplet, such as `*.example.com`.
4. Wait a few minutes, until the droplet has rebooted. Then log in as `ops` and deploy:

   ```
   ssh ops@203.0.113.10
   sudo berth config set default_domain example.com
   sudo berth deploy you/shop
   ```

The script runs once, on the first boot. It:

1. Creates the admin user `ops`, who logs in with your SSH key and may use `sudo`.
2. Switches off SSH logins with a password, and as root.
3. Installs all system updates.
4. Installs Berth with the same script as under [Install](#install), which brings Docker, nginx and Certbot.
5. Reboots, so that a new kernel is in use before anything is deployed.

This way every server is set up the same, nothing is forgotten, and daily work does not happen as root. To use another name than `ops`, change `ADMIN_USER` at the top of the script before pasting it. What the script printed is in `/var/log/cloud-init-output.log` on the droplet.

### Give `ops` a password

The script lets `ops` use `sudo` without a password, because a script that runs on the first boot cannot ask you for one. Until you change that, your SSH key alone is enough to become root. Set a password after the first login:

```
sudo passwd ops
sudo rm /etc/sudoers.d/90-admin-user
```

- The first command asks twice for the new password.
- The second removes the rule that says `NOPASSWD`. `ops` stays in the `sudo` group, so `sudo` keeps working and now asks for the password.
- Keep this order. Without the rule and without a password, `ops` could no longer use `sudo`.
- Before you log out, open a second session and run `sudo true` to check that the password works.

The password is for `sudo` only. Logging in over SSH still needs your key.

The sections below explain each step, for other providers and for servers that already exist.

## What it does

- **Deploys from GitHub.** Each deployment gets its own read-only deploy key. The server never holds a GitHub token.
- **Sets up HTTPS.** nginx forwards the URL to the app, with a Let's Encrypt certificate that renews itself.
- **Keeps deployments apart.** A repo can be deployed several times, such as production and dev. Each URL has its own branch, data, secrets and containers.
- **Keeps secrets on the server.** Values can be set and generated, but never read back. In logs they are masked.
- **Checks every repo.** A Compose file that would put a port on the internet is refused.
- **Works with an agent.** Claude Code can add deployments for the GitHub owners you allow, set secrets, deploy and read logs over SSH. It cannot remove a deployment or open a shell.

Berth is a single program. On the server it runs as a small service; apps keep running without it, and come back after a reboot through Docker itself.

## What you need

- A server with Ubuntu 24.04 or newer, on an x86 or ARM processor, that you can log in to with `sudo`.
- A domain whose DNS records you can change.
- Projects on GitHub with a `compose.yml` that follows [a few rules](#prepare-a-project).
- A firewall from your hosting provider.

## Prepare the server

### Firewall

Berth does not set up a firewall. Use the one your provider runs in front of the server, and attach it when you create the server.

On DigitalOcean that is a Cloud Firewall:

1. In the control panel, open "Networking", then "Firewalls", and create a firewall.
2. Under inbound rules, allow SSH, HTTP and HTTPS from everywhere, and nothing else.
3. Leave the outbound rules as they are.
4. Apply the firewall to the droplet. A firewall that exists already can be picked while creating a droplet.

| Inbound port | For |
| --- | --- |
| TCP 80 and 443 | Visitors and Let's Encrypt |
| TCP 22 | SSH, for you and for the agent that deploys |

**Don't use UFW**, although most guides for a new Ubuntu server enable it. On a server with Docker it does not do what it shows:

- Docker writes its own firewall rules, and they come before UFW's. A container port published as `3306:3306` is open to the internet while `ufw status` lists it as closed.
- The provider's firewall sits outside the server, so nothing on the server can open a port past it.
- With both, every port would have to be opened in two places.

Berth adds a second check of its own: it refuses to deploy a `compose.yml` that publishes a port anywhere but on `127.0.0.1`.

### DNS

Every URL needs a DNS record that points to the server. Either works:

- An `A` record for each URL, such as `shop.example.com`.
- One wildcard record, such as `*.example.com`. Then a new deployment needs no DNS change. Requests for names without a deployment are dropped.

A hostname that [redirects to a deployment](#redirect-another-hostname) needs a record too. A wildcard record does not cover the domain itself, `example.com`.

Add an `AAAA` record only if the server has that IPv6 address. A wrong one stops Let's Encrypt from issuing the certificate.

### An admin user

Log in as a user with `sudo`, not as root, and switch off password logins for SSH. On DigitalOcean, the [quick start](#quick-start-on-digitalocean) script does this, and installs Berth too.

## Install

Run this on the server. A droplet set up with the quick start script has done it already.

```
curl -fsSL https://raw.githubusercontent.com/receter/berth/main/install.sh | sudo bash
```

The script:

1. Installs Docker, nginx, Certbot and Git, where they are missing. Certbot comes from its snap, as its makers recommend, so that it keeps up with Let's Encrypt. The rest are Ubuntu's own packages.
2. Downloads the `berth` program for the server's processor and checks it against its checksum.
3. Creates two users without privileges, `berth-git` and `berth-mcp`, and starts the service `berth-worker`.

It never changes SSH settings, firewall rules or nginx sites that were there before. It ends by printing what to do next.

Then set the domain most of your URLs are under, so that Berth can suggest a URL for a new deployment:

```
sudo berth config set default_domain example.com
```

URLs on any other domain work too.

## Prepare a project

A repo needs four files in its root: `compose.yml`, a `Dockerfile`, `.dockerignore` and `.env.example`. The `compose.yml` follows this pattern:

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

Berth refuses to deploy unless all of these hold:

- Every published port is bound to `127.0.0.1`.
- Exactly one published port uses `${APP_PORT}`. Berth picks that port and points nginx at it.
- No service uses `network_mode: host`.
- Every long-running service has `restart: unless-stopped` or `restart: always`.
- `.env` is not committed to git, and `.dockerignore` lists it.
- Every name in `.env.example` has a value on the server.

Data that must survive a deploy belongs in a named volume, as above. Everything else in the container is replaced each time.

Two commands help on the dev machine. They need Node, and the first one needs Docker:

```
npx @receter/berth check .
npx @receter/berth guide
```

- `check` runs the rules above on the repo in the current folder. It does not start the app.
- `guide` prints the full advice on packaging a project. `guide node-sqlite` adds a `Dockerfile` and the other files for a Vite front end with a Node and SQLite backend, to adapt.

Commit the four files and push before deploying.

## First deploy

Run `berth deploy` on the server with the repo's owner and name. It asks for everything it needs:

```
$ sudo berth deploy you/shop
  URL (shop.example.com):
  Branch (main):
  Add this read-only deploy key to GitHub, then press Enter:
    ssh-ed25519 AAAA... berth-shop.example.com
    https://github.com/you/shop/settings/keys
  Fetching the code
  Checking the repo
  SESSION_SECRET (Enter to generate):
  Fetching the code
  Checking the repo
  Building images
  Starting containers
  Waiting for the app to answer
  Setting up the site
  Cleaning up old images
  Live at https://shop.example.com
```

1. **URL:** press Enter to accept the suggestion, or type another hostname.
2. **Branch:** press Enter for `main`.
3. **Deploy key:** open the link, choose "Add deploy key", paste the line that starts with `ssh-ed25519`, and leave "Allow write access" off. Then press Enter. With the GitHub CLI on your dev machine, this does the same:

   ```
   echo 'ssh-ed25519 AAAA... berth-shop.example.com' | gh repo deploy-key add - --repo you/shop --title shop.example.com
   ```

4. **Secrets:** Berth asks for each name in `.env.example` that has no value yet. What you type is not shown. Press Enter to store a random secret instead.

The first deploy of a URL takes a little longer, because it requests the certificate. If something stops it, fix the cause and run the same command again. Berth then lists the unfinished deployment, and continues it when you pick its number.

## Deploy again

To update a deployment, push to its branch, then name the URL:

```
sudo berth deploy shop.example.com
```

The app is down for a few seconds while the new version replaces the old one. If the build fails, the old version keeps running.

Naming the repo works too. If it has deployments, Berth lists them and asks for a number. There is no default, so that pressing Enter by habit cannot update production:

```
$ sudo berth deploy you/shop
  1) shop.example.com       main   deployed 2 days ago
  2) shop-dev.example.com   dev    deployed 1 hour ago
  3) new deployment
  Number:
```

Choose "new deployment" to deploy the same repo at a second URL, for example from a `dev` branch. It gets its own data and secrets.

In a script there is no one to answer, so pass the URL of an existing deployment:

```
sudo berth deploy you/shop --url shop.example.com
```

To have every push deployed without this command, see [Deploy from a GitHub workflow](#deploy-from-a-github-workflow).

To undo a bad version, revert the commit in git and deploy again. Berth has no rollback, and a revert does not undo changes the app made to its database.

## Secrets

Secrets and other settings live in a `.env` file on the server that only root can read. The app receives them as environment variables.

```
sudo berth env shop.example.com                           # which names are set and missing
sudo berth env shop.example.com STRIPE_KEY                # asks for the value without showing it
sudo berth env shop.example.com MAIL_FROM=shop@example.com
sudo berth env shop.example.com --generate SESSION_SECRET # stores a new random secret
sudo berth env shop.example.com --unset STRIPE_KEY
```

- A change applies at the next deploy.
- A value can never be shown again, only replaced.
- A value given as `KEY=VALUE` stays in the shell's history and in sudo's log, so use the asking form for secrets.
- `berth logs` masks every value of 8 or more characters. Shorter ones are not masked.
- A value cannot contain a single quote or a line break, or end with a backslash.

## Deploy with Claude Code

Berth includes an MCP server, so an agent can deploy for you. It is reached over SSH, with a key that can start the MCP server and nothing else. No extra port is opened.

1. On the dev machine, make a key for this purpose only:

   ```
   ssh-keygen -t ed25519 -N "" -C berth-mcp -f ~/.ssh/berth_mcp
   ```

2. On the server, allow it. Paste the one line from `~/.ssh/berth_mcp.pub`:

   ```
   sudo berth mcp-key add 'ssh-ed25519 AAAA... berth-mcp'
   ```

3. On the server, name the GitHub users or organizations whose repos the agent may add deployments for:

   ```
   sudo berth config set allowed_owners you,your-org
   ```

4. On the dev machine, add the server to Claude Code, with your server's address:

   ```
   claude mcp add --scope user berth -- ssh -T -i ~/.ssh/berth_mcp -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new berth-mcp@203.0.113.10
   ```

   The last option lets the first connection trust the server's host key without a question, which an agent could not answer. A later change of that key is still refused.

Then ask Claude Code, for example, to "deploy you/shop to shop.example.com with Berth". It adds the deploy key with the GitHub CLI on your machine, deploys, sets or generates the secrets that the first deploy asks for, and watches the result. For a project without Docker files, it reads Berth's guide and writes them first.

The agent has these tools:

| Tool | What it does |
| --- | --- |
| `list_deployments` | Lists all deployments |
| `create_deployment` | Adds a deployment of an allowed owner's repo and returns its deploy key |
| `deploy` | Starts a deploy and returns at once. Leaves a deployment that a workflow deploys alone, unless you asked for a deploy by hand |
| `status` | Shows the progress and result of a deploy |
| `logs` | Returns the last 200 lines of app output, with secrets masked |
| `set_env` | Sets, generates or removes secrets listed in `.env.example`; never returns a value |
| `get_guide` | Returns the packaging guides and template files |

- The agent cannot remove a deployment, change settings, read a secret or open a shell on the server.
- It can add deployments only for the owners in `allowed_owners`, and until you set that list it can add none. `sudo berth config` shows the list.
- It can set only the names that a repo's `.env.example` lists. Other names, such as `NODE_OPTIONS`, can change what an app runs. `sudo berth env` on the server has no such limit.
- **Treat the agent's key like a key to the server.** Berth runs what a repo says as root, and whoever holds the key can deploy any branch of any repo of the allowed owners. Allow only owners whose repos and branches you trust, and keep the key on a machine you trust.
- Claude Code asks before each tool call. Don't switch that off for `create_deployment` and `deploy`.
- Any MCP client that can start a server with a command can use the same `ssh` command.

`sudo berth mcp-key` lists the allowed keys, and `sudo berth mcp-key remove 1` removes the first.

## Deploy from a GitHub workflow

A workflow can deploy a deployment whenever its branch is pushed, so that nobody has to run `berth deploy`. It logs in to the server with a key that can deploy this one deployment, and do nothing else.

With Claude Code connected, ask it to "set up a workflow that deploys shop.example.com". It follows the same steps, and asks you to run the one command on the server.

Deploy the project by hand first, so that its secrets are set and it works. Then:

1. On your dev machine, make a key for this deployment without a passphrase, outside the repo, and store the private half as a secret of the repo:

   ```
   ssh-keygen -t ed25519 -N "" -C "shop.example.com workflow" -f ~/berth_deploy
   gh secret set BERTH_DEPLOY_KEY --repo you/shop < ~/berth_deploy
   ```

2. On the server, allow the public half for the deployment. It is the one line in `~/berth_deploy.pub`:

   ```
   sudo berth remote-deploy add shop.example.com 'ssh-ed25519 AAAA... shop.example.com workflow'
   ```

   Berth prints the workflow file for the next step, with the deployment's branch and your server's host key filled in.

3. On your dev machine, delete both halves. GitHub and the server have what they need:

   ```
   rm ~/berth_deploy ~/berth_deploy.pub
   ```

4. In the repo, add that file as `.github/workflows/deploy.yml`, and push it:

   ```yaml
   name: Deploy
   on:
     push:
       branches: ["main"]
   jobs:
     deploy:
       runs-on: ubuntu-latest
       concurrency: berth-shop.example.com
       steps:
         - name: Deploy with Berth
           env:
             BERTH_DEPLOY_KEY: ${{ secrets.BERTH_DEPLOY_KEY }}
             BERTH_HOST_KEY: ssh-ed25519 AAAA...
           run: |
             install -m 600 /dev/null key
             echo "$BERTH_DEPLOY_KEY" > key
             echo "* $BERTH_HOST_KEY" > known_hosts
             ssh -T -i key -o UserKnownHostsFile=known_hosts -o StrictHostKeyChecking=yes berth-deploy@203.0.113.10
   ```

   If you reach the server at another address or name than the one Berth printed, put that after `berth-deploy@`.

From then on every push to `main` is deployed. The workflow run shows the steps of the deploy, and fails if the deploy fails.

- **A push now goes live by itself.** Until now someone had to deploy it. Protect the branch, because whoever can push to it can take over the server.
- The key can only start a deploy of this one deployment, from the branch it already has. The workflow cannot pass anything in, and the key opens no shell. A leaked key can redeploy the site and nothing more.
- `BERTH_HOST_KEY` is the server's public host key, so that the workflow talks to your server only. It is not a secret. The `*` in front of it makes it apply whatever address the server is reached at.
- `branches` must name the deployment's branch. To run tests first, add the `deploy` job to the workflow that tests, with `needs:` naming the test job.
- The deploy log is not printed, because the workflow logs of a public repo are public. After a failed deploy, read it on the server with `sudo berth status shop.example.com`.
- `concurrency` makes runs for this deployment wait for each other. Berth refuses a deploy while another one is running for the same deployment.
- `sudo berth deploy` still works. An agent is told that a workflow deploys the deployment, and leaves it alone unless you ask it for a deploy by hand.
- A second deployment of the same repo, such as one of a `dev` branch, gets a key, a secret and a file of its own: `BERTH_DEPLOY_KEY_DEV` and `deploy-dev.yml`.
- `sudo berth remote-deploy` lists the keys, and `sudo berth remote-deploy remove 1` removes the first. Removing a deployment removes its keys.
- If the server is rebuilt, the runs fail with "Host key verification failed", because the new server has another host key and has lost the key list. Repeat the steps.

## Redirect another hostname

A deployment has one URL. Other hostnames can redirect to it, so that `example.com` leads to `www.example.com`, or an old domain to a new one:

```
sudo berth redirect add www.example.com example.com
```

The deployment's URL comes first, then the hostname that will redirect to it. Point the DNS record of that hostname to the server before you run the command.

- Every request to the hostname is answered with a redirect to the same path at the URL, over HTTPS.
- Berth asks Let's Encrypt for a new certificate that names both, which can take a minute. If Let's Encrypt cannot reach the hostname, nothing changes and the message says why.
- For a deployment that is not deployed yet, the redirect is only saved. The first deploy sets it up with the site.
- `sudo berth redirect` lists the redirects, and `sudo berth redirect remove www.example.com example.com` takes one away.
- `www` is a hostname like any other. To serve the site at `example.com` instead, create the deployment with that URL and add `www.example.com` as the redirect.
- The app is always served at one URL. To change it, create a new deployment and move the data.
- An agent sees the redirects but cannot change them.

## Bring existing data

To move a file from an older setup, such as an SQLite database, into the volume of a deployment, deploy once first, so that the volume exists. Copy the file to your home folder on the server, then run this there:

```
dir=/srv/berth/shop.example.com/repo
sudo docker compose --project-directory $dir stop
sudo docker compose --project-directory $dir cp ~/app.db app:/app/data/app.db
sudo docker compose --project-directory $dir run --rm --no-deps --user root --entrypoint chown app --reference=/app/data /app/data/app.db
sudo docker compose --project-directory $dir start
```

- The first line names the checkout of the deployment. Only root can enter that folder, so the commands point Compose at it instead of changing into it.

- `app` is the name of the service in `compose.yml`, and `/app/data` is where it mounts the volume.
- The app is stopped first, so that it does not write to the file while it is replaced. Expect downtime.
- The copy overwrites a file of the same name. An SQLite database can have files ending in `-wal` and `-shm` beside it. Copy them as well if the old setup has them. Otherwise delete the ones that the new app has created, while the app is stopped: `sudo docker compose --project-directory $dir run --rm --no-deps --user root --entrypoint rm app -f /app/data/app.db-wal /app/data/app.db-shm`
- The `chown` line gives the file to the user that owns the data folder, which is the user the app runs as. Without it, the app often cannot write, and SQLite reports a "readonly database".
- A folder is copied the same way, with `chown -R` in place of `chown`.
- An agent that is connected to Berth knows these steps from its guide and can prepare the commands for a project. It cannot run them, because they need sudo on the server.

## Commands

On the server, with `sudo`:

| Command | What it does |
| --- | --- |
| `berth deploy <owner/repo>` | Adds a deployment, or updates one after asking which |
| `berth deploy <url>` | Updates the deployment at that URL |
| `berth list` | All deployments, with branch, commit and health, and the hostnames that redirect to them |
| `berth status <target>` | The last deploy, health, and which `.env` names are set |
| `berth logs <target>` | The last 200 lines of app output |
| `berth env <target> [...]` | Shows or sets [secrets](#secrets) |
| `berth remove <target>` | Deletes a deployment and all its data |
| `berth config` | Shows the two settings |
| `berth config set default_domain <domain>` | Changes the domain that URLs are suggested under |
| `berth config set allowed_owners <owner,owner>` | Changes whose repos an agent may add deployments for |
| `berth mcp-key [add <key> \| remove <number>]` | Shows or changes which SSH keys an agent may use |
| `berth remote-deploy [add <url> <key> \| remove <number>]` | Shows or changes which SSH keys may [deploy from a workflow](#deploy-from-a-github-workflow) |
| `berth redirect [add <url> <hostname> \| remove <url> <hostname>]` | Shows or changes which other hostnames [redirect to a deployment](#redirect-another-hostname) |
| `berth setup` | Repairs Berth's own files and restarts its service |

A `<target>` is a URL such as `shop.example.com`, or a repo such as `you/shop` if it has only one deployment.

`berth deploy` takes `--url <url>` and `--branch <branch>` to skip its questions. A branch is fixed after the first deploy.

Anywhere, including the dev machine through `npx @receter/berth`:

| Command | What it does |
| --- | --- |
| `berth check [folder]` | Checks a repo against the rules |
| `berth guide [stack]` | Prints the packaging guide, with templates for a stack |
| `berth version` | Prints the version |

### Remove a deployment

```
sudo berth remove shop-dev.example.com
```

This deletes everything that belongs to the URL: its containers and images, its volumes with all data, its `.env`, the checkout, the site, the certificate, its redirects and its remote-deploy keys. Berth lists that and asks you to type the URL before it does anything. Berth does not touch GitHub: if the deploy key is still listed in the repo's settings there, delete it there.

## Update Berth

Run the install command again:

```
curl -fsSL https://raw.githubusercontent.com/receter/berth/main/install.sh | sudo bash
```

It says which version it replaces, with a link to what changed, then replaces the program and restarts the service. Settings, deployments and running apps are left alone, and sites stay up. If the new version does not start, the script puts the previous one back.

- While a deploy is running, the script updates nothing and says so, because the restart would stop that deploy halfway. Run it again when the deploy has finished.
- An agent that is connected during the update keeps the old tools until it reconnects.

To install a certain version instead of the latest, for example to go back to the one before:

```
curl -fsSL https://raw.githubusercontent.com/receter/berth/main/install.sh | sudo BERTH_VERSION=0.2.1 bash
```

An older version knows nothing of what a newer one added, so read the release notes in between before going back.

On a dev machine, `npx @receter/berth` fetches the current version by itself.

## Where things are

| Path | What |
| --- | --- |
| `/srv/berth/<url>/repo` | The checkout of a deployment, with its `.env` |
| `/srv/berth/<url>/deploy_key` | Its deploy key |
| `/var/lib/berth/state.json` | The list of deployments and their deploys, and the two settings |
| `/var/lib/berth/audit.log` | Every action, with its time and whether a person or the agent asked for it |
| `/etc/nginx/conf.d/berth-<url>.conf` | The nginx site of a deployment |
| `/etc/letsencrypt/live/<url>/` | Its certificate |

Docker names a deployment's containers and volumes after its URL, with hyphens for dots: `shop-example-com-app-1`.

Berth makes no backups. Back up the whole server, or at least the Docker volumes and `/srv/berth`.

## Fixing common problems

Start with `sudo berth status <url>`. For a failed deploy it shows the step that failed, the reason and the last lines of the log.

### "Let's Encrypt cannot reach http://…/ from the internet yet"

The URL, or a hostname that should redirect to it, does not lead to this server from outside. The app itself runs. Berth tests this before it asks for a certificate, so a failure here costs nothing.

- Check the DNS record: `dig +short shop.example.com` should print the server's address. A new record can take a while to spread.
- Check that the provider's firewall allows TCP 80.
- Check for an `AAAA` record that points somewhere else: `dig +short AAAA shop.example.com`.

Then run the command that the message ends with.

### "Let's Encrypt did not issue a certificate"

The test passed but the real request failed; the log in `sudo berth status` says why. Berth does not retry by itself, because Let's Encrypt limits failed attempts. Its other limit is 50 certificates a week for one domain with all its subdomains. Deploy again once the cause is fixed.

### "These names from .env.example have no value yet"

Set each one, then deploy again:

```
sudo berth env shop.example.com STRIPE_KEY
```

### "GitHub did not let this server read you/shop"

The deploy key is missing on GitHub, was added to another repo, or the repo name is wrong. `sudo berth status shop.example.com` prints the key again. Add it under the repo's Settings, Deploy keys.

### "This server could not reach you/shop on GitHub"

The deploy key was not the problem: the server did not get as far as GitHub, or GitHub's host key is not the one Berth pinned. The message ends with what `ssh` said. Check the server's network and [githubstatus.com](https://www.githubstatus.com), then deploy again. If GitHub has changed its host keys, update Berth.

### "This server already has a certificate for shop.example.com"

Another site on the server used that URL before Berth. Remove its nginx config, reload nginx, then delete the certificate with `sudo certbot delete --cert-name shop.example.com` and deploy again.

### "The repo breaks these rules"

The message lists them. Run `npx @receter/berth check .` in the repo on your dev machine until it passes, push, and deploy again.

### "The build failed; the previous version keeps running"

The log shows the output of `docker compose build`. Build the project on your dev machine with `docker compose build` to find the cause.

### "The app did not answer on http://127.0.0.1:…/"

The new version started, but its home page did not answer within 60 seconds with a status below 500. Read `sudo berth logs shop.example.com`. Common causes:

- The app listens only on `localhost` inside the container. It must listen on all interfaces.
- The app listens on another port than the one after `${APP_PORT}:` in `compose.yml`.
- The app crashes at start, often because a setting is missing or the data folder is not writable.

### The site shows "502 Bad Gateway"

nginx works but the app does not answer. `sudo berth status shop.example.com` shows whether it is up, and `sudo berth logs shop.example.com` shows why not.

### "The Berth worker is not running"

```
sudo systemctl status berth-worker
sudo journalctl -u berth-worker -n 50
sudo berth setup
```

The first two show what happened; `berth setup` rewrites Berth's own files and starts the service again. Apps and sites keep running while the worker is down.

### Requests for unknown names show another site

If nginx was on the server before Berth, one of its sites may still be the default for plain HTTP. `berth setup` says so when it finds one. On a new server this is Ubuntu's welcome page:

```
sudo rm /etc/nginx/sites-enabled/default && sudo berth setup
```

### Claude Code cannot connect

- `claude mcp list` shows whether the `berth` server connects.
- On the server, `sudo berth mcp-key` must list the key from `~/.ssh/berth_mcp.pub`.
- If the server was rebuilt at the same address, its host key changed. Remove the old one with `ssh-keygen -R 203.0.113.10`.

## Limits

- **No rollback.** Revert in git and deploy again.
- **No backups.** Berth relies on the server's own backups.
- **Hostnames of up to 46 characters.** nginx as Ubuntu installs it takes no longer ones.
- **One URL per app.** Other hostnames can redirect to it, but an app is not served at two.
- **One server.** There is no clustering and no zero-downtime deploy.
- **GitHub only**, and Ubuntu only.
- **Trusted code only.** Berth does not isolate projects from the server or from each other.

## License

MIT. See [LICENSE](LICENSE).
