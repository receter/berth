# Berth

Berth deploys trusted Docker Compose projects from GitHub to our own server, each on its own HTTPS hostname. It is a single Go program with a command line and an MCP server. `SPEC.md` says what to build. This file holds the working rules, and the reasons behind decisions that would otherwise be reopened.

If the two files disagree, stop and ask.

## Working rules

- Build one stage from the spec at a time. Don't start the next one until the current one has been tested on a real server.
- Never run the installer, `berth setup` or the worker on the dev machine. Use a disposable Ubuntu 24.04 server.
- Never test on the server that hosts the existing projects.
- Write tests first for input validation, repo checks and generated nginx configs.
- Keep dependencies few. Ask before adding one.
- Publish to npm from GitHub Actions with trusted publishing, so no npm token is stored. The packages must not use install scripts.
- Add the MIT `LICENSE` and a short placeholder `README.md` in the first commit. Write the full README in stage 6, and run every command in it before publishing.
- The GitHub repo is public. Never commit secrets, real server addresses or tokens.

## Security rules for the code

The worker runs as root, so these are not optional:

- Run `git`, `docker`, `nginx` and `certbot` with separate arguments. Never build a shell string.
- Give names, hostnames and repo addresses their own Go types that can only be created through validation.
- Validate in the worker, even if the MCP server or command line already did.
- Run `git` as `berth-git`, never as root.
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
| No Docker access for `berth-git` or `berth-mcp` | Membership of the `docker` group is effectively root. |
| Deployments identified by their URL | A repo can have several, such as production and dev, and the URL is the name people already use. |
| One shared `berth-git` user, not one per deployment | Fewer moving parts, and no 32-character limit on names. Accepted: a flaw in git or ssh could expose the read-only keys of other deployments. Decided 2026-12-28, "for now". |
| Checkout in `<hostname>/repo`, with the deploy key beside it | Mixing them could copy the key into an image or let `git clean` delete it. |
| nginx configs in `/etc/nginx/conf.d` | nginx loads them as root, so they must not sit in a folder a less privileged user owns. A dangling symlink would also block reloads for every site. |
| `/srv/berth`, not `/var/www` | Web servers traditionally serve files from `/var/www`. A wrong root there could expose `.env` files and keys. |
| `COMPOSE_PROJECT_NAME` in every `.env` | Compose names things after the folder, and every checkout folder is called `repo`. Without it, projects would share containers and volumes. |
| One certificate per deployment, no wildcard certificate | No DNS token is needed on the server, and a leaked key affects only one site. A wildcard DNS record is still fine. |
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
| `berth-mcp` has a shell, but a root-owned key list | sshd needs a shell to start the forced command. Every key in the list is written by Berth with `restrict,command="berth mcp"`, and the user cannot edit the list or its home folder. |
| The official MCP SDK, although it brings eight indirect modules | The spec asks for it, and it keeps up with the protocol. A hand-written stdio server would be about 200 lines with no dependencies; reconsider if the SDK becomes a burden. |
| State in a JSON file, not SQLite | The data is small and only the worker writes it. This removed the one large dependency. |
| `remove` deletes the data too | Data belongs to a URL, so a removed deployment should leave nothing behind. It warns and asks for the URL first. |
| A numbered list, not an arrow-key menu | No raw terminal handling, and still no default that Enter could pick by habit. |
| No rollback | Accepted for version 1. Revert in git and deploy again. |
| No backups in Berth | Daily server backups already exist. |

## nginx template

This is based on the config used for existing sites. It uses `127.0.0.1` instead of `localhost`, which can resolve to IPv6, where the app isn't listening.

```nginx
server {
    listen 80;
    listen [::]:80;
    server_name {{hostname}};

    location /.well-known/acme-challenge/ {
        root /var/lib/berth/acme;
    }
    location / {
        return 301 https://$host$request_uri;
    }
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name {{hostname}};

    ssl_certificate     /etc/letsencrypt/live/{{hostname}}/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/{{hostname}}/privkey.pem;

    client_max_body_size 50M;

    location / {
        proxy_pass http://127.0.0.1:{{port}};
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection 'upgrade';
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_cache_bypass $http_upgrade;
    }
}
```

- Before the certificate exists, write only the port 80 block, without the redirect.
- Use `certbot certonly --webroot`, not `--nginx`, so Certbot never edits our files.
- Ubuntu 24.04 ships nginx 1.24, which needs `listen 443 ssl http2`. The separate `http2 on` directive arrived in 1.25.1.
- nginx must be able to read `/var/lib/berth/acme`, while `state.json` and `audit.log` in the same folder stay root only.

## Points to settle while building

- **Secrets before the first deploy.** The names come from `.env.example`, which needs a checkout. `deploy` therefore clones first, then asks for missing values in a terminal. Over MCP it stops and lists them.
- **Default nginx site.** The installer removes Ubuntu's welcome site when it installed nginx itself. If nginx was there before, setup leaves its sites alone: Berth then drops unknown hostnames on port 443 only, and setup explains the clash on port 80.
- **Who is on the socket.** Settled in stage 4: the worker asks the kernel which user connected. Root is the command line and may do everything. `berth-mcp` is the MCP server and gets only the actions that have an MCP tool. Anyone else is refused.

## Releasing

1. Check that `main` is what should ship, then push a tag such as `v0.2.0`.
2. `.github/workflows/release.yml` tests, builds, creates the GitHub release that `install.sh` downloads from, and publishes the six npm packages with the same version.

- `scripts/build-release.sh <version>` builds the same files into `dist/` without publishing anything.
- npm knows the workflow by its file name. Renaming `release.yml` breaks publishing until the trusted publisher of each package is replaced.
- A new platform needs a line in `scripts/build-release.sh`, an entry in `npm/berth/package.json`, one publish by hand and its own trusted publisher.
- A release that stopped halfway can be run again: versions that are already published are skipped.

## Moving an existing project to Berth

Done by hand over SSH; there is no `adopt` command. Expect downtime.

1. Stop the old app and copy its data somewhere safe. For SQLite, include the `-wal` and `-shm` files if they exist.
2. Remove the old nginx config, reload nginx, then remove the old certificate with `certbot delete --cert-name <hostname>`. Its renewal settings belong to the old setup.
3. Create and deploy the project with Berth.
4. In `/srv/berth/<hostname>/repo`, run `sudo docker compose stop`.
5. Delete the new, empty database files, including `-wal` and `-shm`, then copy the old ones into the `data` volume.
6. Set the owner to the user the container runs as. Otherwise SQLite often fails with a "readonly database" error.
7. Run `sudo docker compose start` and check the site.
8. Delete the old folder and volumes only once everything works. `docker compose down -v` deletes data, so don't use it before then.
