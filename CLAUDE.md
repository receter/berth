# Berth

Berth deploys trusted Docker Compose projects from GitHub to our own server, each on its own HTTPS hostname. It is a single Go program with a command line and an MCP server. `SPEC.md` says what to build. This file holds the working rules, and the reasons behind decisions that would otherwise be reopened.

If the two files disagree, stop and ask.

## Working rules

- Test a change to the worker, setup or the installer on a real server before it is released.
- Never run the installer, `berth setup` or the worker on the dev machine. Use a disposable Ubuntu 24.04 server.
- Never test on the server that hosts the existing projects.
- Write tests first for input validation, repo checks and generated nginx configs.
- Keep dependencies few. Ask before adding one.
- Publish to npm from GitHub Actions with trusted publishing, so no npm token is stored. The packages must not use install scripts.
- Run every command that is added to the README before publishing it.
- The GitHub repo is public. Never commit secrets, real server addresses or tokens.

## Security rules for the code

The worker runs as root, so these are not optional:

- Run `git`, `docker`, `nginx` and `certbot` with separate arguments. Never build a shell string.
- Give names, hostnames and repo addresses their own Go types that can only be created through validation.
- Validate in the worker, even if the MCP server or command line already did.
- Run `git` as `berth-git`, never as root.
- A key in the list of `berth-mcp` or `berth-deploy` is only ever written by Berth, with `restrict` and a forced command. The only variable part is the hostname of a remote-deploy key, which is a validated hostname.
- Git hands its ssh command to a shell, so that command is a constant. The path of the deploy key reaches it through an environment variable.
- `berth-git` owns the checkout, so root must not follow symlinks when writing there. Write to a temporary file, then rename it. The deployment folder around the checkout belongs to root.
- `docker compose config` prints resolved secrets. Never log its output or return it in an error.
- Quote values written to `.env` correctly. Compose treats `$` as a variable.
- Never return a secret value through MCP or the command line. Only return names and whether they are set.
- App logs are untrusted text. Return them as data.

## Decisions and why

| Decision | Reason |
| --- | --- |
| Go | One file to install, no runtime on the server. Rust was considered; Go is quicker to write and easier to read later. |
| Our own build, not Dokku | We want Compose files, our own folder layout and full control. |
| The name Berth | Other small tools use it. We know, and are keeping it. |
| Compose file from the repo, not generated | All projects are our own trusted code. The accepted risk is that anyone who can push to main can gain root. |
| An agent may add deployments only for the owners in `allowed_owners` | "Our own code" was not enforced: the holder of an agent key could deploy a repo of their own and gain root. Root on the command line is not held to the list. Accepted: the key still reaches every branch of every repo of those owners. Decided 2026-12-30. |
| An agent may set only `.env` names from `.env.example` | Names such as `NODE_OPTIONS` or `COMPOSE_PROFILES` are instructions, and let a key holder run code in an app and read its secrets. Accepted: the agent deploys once before it can set values, because the names come from the checkout. Decided 2026-12-30. |
| No Docker access for `berth-git` or `berth-mcp` | Membership of the `docker` group is effectively root. |
| Deployments identified by their URL | A repo can have several, such as production and dev, and the URL is the name people already use. |
| A second hostname only redirects, and only the command line adds one | Serving an app at two hostnames makes the app deal with both, in cookies and links, and a deployment would no longer be named by one URL. A redirect is one more nginx block and one more name in the certificate. `www` gets no special case: the direction is chosen by which hostname the deployment is created with. Agents cannot add one, so an agent key cannot request certificates for more hostnames. Decided 2026-12-31. |
| `berth redirect add <url> <hostname>`: the deployment first | Every other command names the deployment first, and it is the order of `ln`: the existing thing, then the new name. The wrong order always fails, because the first must be a deployment and the second must not be. Decided 2026-12-31. |
| One shared `berth-git` user, not one per deployment | Fewer moving parts, and no 32-character limit on names. Accepted: `berth-git` owns every checkout, and root's Docker builds from them. A flaw in git or ssh that runs code as `berth-git` could therefore reach the read-only keys of all deployments, and root at the next deploy. Decided 2026-12-28, "for now". |
| Checkout in `<hostname>/repo`, with the deploy key beside it | Mixing them could copy the key into an image or let `git clean` delete it. |
| nginx configs in `/etc/nginx/conf.d` | nginx loads them as root, so they must not sit in a folder a less privileged user owns. A dangling symlink would also block reloads for every site. |
| `/srv/berth`, not `/var/www` | Web servers traditionally serve files from `/var/www`. A wrong root there could expose `.env` files and keys. |
| `COMPOSE_PROJECT_NAME` in every `.env` | Compose names things after the folder, and every checkout folder is called `repo`. Without it, projects would share containers and volumes. |
| One certificate per deployment, no wildcard certificate | No DNS token is needed on the server, and a leaked key affects only one site. A wildcard DNS record is still fine. The certificate also names the deployment's redirects, and Berth reads the names from the certificate itself to tell whether it must be requested again. |
| No domain registration; a Certbot dry run before the real request | Any domain works once its DNS points here. The dry run tests from the internet, as Let's Encrypt will, and catches wrong DNS and a closed port 80 without counting against the limits. |
| Certbot from its snap, not Ubuntu's package | Certbot's makers recommend it. Ubuntu 24.04 stays at Certbot 2.9, while Let's Encrypt shortens certificates to 64 days in February 2027 and 45 days in February 2028 and changes how renewal is timed. Accepted: snapd is needed, and a tool that runs as root updates itself. A Certbot that is already installed is left alone. Decided 2026-12-29. |
| The DigitalOcean script ends by running `install.sh` | One script takes a new droplet to a server that is ready to deploy, and nginx, Certbot and the welcome site are still handled in one place. Decided 2026-12-29. |
| No Let's Encrypt email | Let's Encrypt stopped sending expiry warnings in 2025. Certbot's timer renews. |
| `gh repo deploy-key add` on the dev machine | It uses the existing GitHub login, so the server never holds a GitHub token. |
| Docker guides served over MCP | Every dev machine gets the version that matches the server's checks. |
| npm package `@receter/berth` wraps the Go binary | Our projects already use Node, so npm is the easiest install. Rewriting the checks in JavaScript would create a second set of rules that drifts. The plain name `berth` is taken on npm. |
| Six npm packages, not one with every binary | A download is 3 to 4 MB instead of 16 MB. Accepted: six packages to publish and six trusted publishers to set up. Decided 2026-12-29. |
| First npm version published by hand | npm adds a trusted publisher only to a package that exists. Every later version comes from the release workflow. |
| Actions in the release workflow pinned to commits | The job can publish to npm and GitHub, and a tag such as `v7` can be moved. |
| `node:24-slim` in the guide, not Alpine | Packages with compiled parts, such as `better-sqlite3`, ship ready-made binaries for Debian more reliably. The base image is stored once for all projects, so its size matters little. |
| The provider's firewall, not UFW | Docker publishes ports past UFW, so UFW would not protect them. One firewall also means each port is opened in one place. Decided 2026-12-27. |
| MCP over SSH, not WireGuard | No VPN to set up, no token and no listening port. The key is restricted to starting the MCP server. SSH stays reachable. Decided 2026-12-28. |
| Deploys from a workflow over SSH, with a key for one deployment | It reuses what MCP has: no listening port, no token, and a forced command. A webhook would be a public entry to a root worker; polling could not wait for tests or show a result. The key reaches one URL and its fixed branch. Accepted: a push to that branch reaches the server without anyone deploying it. Decided 2026-12-31. |
| A second user, `berth-deploy`, not `berth-mcp` for both | The worker can then tell a remote-deploy key from an agent and offer it only deploy and status, and deploying has nothing to do with MCP. Accepted: one more user, and a group, `berth`, for the socket. Decided 2026-12-31. |
| The workflow checks the server's host key, which is written in the workflow file | A runner knows no host keys, so `accept-new` would trust whatever answers. The key is public, so it needs no secret, and a `*` in front of it makes the line independent of the server's address. We first decided against the check, for the cost of a secret and for workflows that break when a server is rebuilt. Both were wrong: no secret is needed, and a rebuilt server has lost its remote-deploy keys anyway. An agent also added the check by itself, in its own form. Reversed 2026-12-31. MCP keeps `accept-new`, because the dev machine remembers the key after the first connection. |
| One workflow file, from `guides.Workflow`, in the guide, the README and `berth remote-deploy add` | Agents set workflows up, and each made its own choices where the guide left one open. Fixed names and one file make every project look the same. A test keeps the three copies identical. Decided 2026-12-31. |
| A remote deploy prints no deploy log | Workflow logs of a public repo are public, and the log holds build output. |
| The MCP `deploy` tool holds back when a workflow deploys the deployment | An agent would otherwise double the workflow's deploys by habit. It is a guard in the MCP server, not a rule of the worker: `by_hand` gets past it once the user asks. Decided 2026-12-31. |
| `berth-mcp` and `berth-deploy` have a shell, but root-owned key lists | sshd needs a shell to start the forced command. Every key in a list is written by Berth with `restrict` and a forced command, and the users cannot edit their list or their home folder. |
| The official MCP SDK, although it brings eight indirect modules | The spec asks for it, and it keeps up with the protocol. A hand-written stdio server would be about 200 lines with no dependencies; reconsider if the SDK becomes a burden. Looked at again on 2026-12-30 and kept: the SDK is about 2 MB of the binary. |
| State in a JSON file, not SQLite | The data is small and only the worker writes it. This removed the one large dependency. |
| No config file; the two settings are in the state file | The file needed its own parser and editor for very little. Accepted: settings are changed with `berth config set`, not by hand. Decided 2026-12-30. |
| Deployments always in `/srv/berth`, no setting for it | A disk mounted there does the same. Decided 2026-12-30. |
| Secrets are asked for after the first clone | The names come from `.env.example`, which needs a checkout. In a terminal `deploy` asks for the missing values; over MCP it stops and lists them. |
| Ubuntu's welcome site is removed only by the installer, and only when it installed nginx | Sites that were there before are left alone. Berth then drops unknown hostnames on port 443 only, and setup explains the clash on port 80. |
| The worker asks the kernel who is on the socket | No token to store or leak. Root is the command line and may do everything; `berth-mcp` gets only the actions that have an MCP tool; `berth-deploy` gets only deploy and status; anyone else is refused. |
| `remove` deletes the data too | Data belongs to a URL, so a removed deployment should leave nothing behind. It warns and asks for the URL first, and has no flag that skips the question; a script can pipe the URL in. |
| A numbered list, not an arrow-key menu | No raw terminal handling, and still no default that Enter could pick by habit. |
| No update while a deploy is running | Restarting the worker stops a deploy halfway, and a workflow can start one at any time. `berth setup` checks first and ends with exit code 3; `install.sh` then puts the previous binary back without running its setup, which would restart the worker after all. Decided 2026-12-31. |
| No `berth update` command, and no check for new versions | The one-line install command already updates. A command would repeat the installer in Go or start a shell pipeline as root, and a version check would add a network call to `berth version`. Decided 2026-12-31. |
| The commands for bringing data in are the same in the README and the guide | An agent prepares them for the user, who runs them with sudo. A test keeps the two copies identical. They use `--project-directory`, because only root can enter a deployment's folder. Decided 2026-12-31. |
| Hostnames of at most 46 characters | nginx keeps site names in a table whose entries hold 46 characters at Ubuntu's default size; one longer name fails `nginx -t` once a second site exists. Measured with nginx 1.24 and confirmed on a server with a hostname of 51. Raising `server_names_hash_bucket_size` in `berth.conf` would lift the limit, but it is an error if any other file sets it too. Decided 2027-01-01. |
| No rollback | Accepted for version 1. Revert in git and deploy again. |
| No backups in Berth | Daily server backups already exist. |

## nginx

The template is in `internal/nginx/nginx.go`, and its test pins the output. It is based on the config used for existing sites, with `127.0.0.1` instead of `localhost`, which can resolve to IPv6, where the app isn't listening.

- Before the certificate exists, write only the port 80 block, without the redirect.
- Use `certbot certonly --webroot`, not `--nginx`, so Certbot never edits our files.
- When the hostnames of a certificate change, pass `--renew-with-new-domains`, so Certbot replaces the certificate without asking.
- Ubuntu 24.04 ships nginx 1.24, which needs `listen 443 ssl http2`. The separate `http2 on` directive arrived in 1.25.1.
- nginx must be able to read `/var/lib/berth/acme`, while `state.json` and `audit.log` in the same folder stay root only.

## Releasing

1. Check that `main` is what should ship, then push a tag such as `v0.2.0`.
2. `.github/workflows/release.yml` tests, builds, creates the GitHub release that `install.sh` downloads from, and publishes the six npm packages with the same version.

- Only plain versions such as `0.2.0` can be released. A tag with a suffix, such as `v0.2.0-rc.1`, fails at the build step and publishes nothing, because GitHub would still mark its release as the latest, which `install.sh` installs.
- `scripts/build-release.sh <version>` builds the same files into `dist/` without publishing anything.
- npm knows the workflow by its file name. Renaming `release.yml` breaks publishing until the trusted publisher of each package is replaced.
- A new platform needs a line in `scripts/build-release.sh`, an entry in `npm/berth/package.json`, one publish by hand and its own trusted publisher.
- A release that stopped halfway can be run again: versions that are already published are skipped.

## Moving an existing project to Berth

Done by hand over SSH; there is no `adopt` command. Expect downtime.

1. Stop the old app and copy its data somewhere safe. For SQLite, include the `-wal` and `-shm` files if they exist.
2. Remove the old nginx config, reload nginx, then remove the old certificate with `certbot delete --cert-name <hostname>`. Its renewal settings belong to the old setup.
3. Create and deploy the project with Berth.
4. Stop the new app with `sudo docker compose --project-directory /srv/berth/<hostname>/repo stop`. Only root can enter that folder, so `cd` there fails.
5. Delete the new, empty database files, including `-wal` and `-shm`, then copy the old ones into the `data` volume. The README has the commands, under "Bring existing data".
6. Set the owner to the user the container runs as. Otherwise SQLite often fails with a "readonly database" error.
7. Start the app again in the same way, with `start`, and check the site.
8. Delete the old folder and volumes only once everything works. `docker compose down -v` deletes data, so don't use it before then.
