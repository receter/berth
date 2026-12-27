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
- Run `git` as `<name>-deploy`, never as root.
- The deploy user owns the project folder, so root must not follow symlinks when writing there. Write to a temporary file, then rename it.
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
| No Docker access for deploy users | Membership of the `docker` group is effectively root. |
| Checkout in `<name>/repo`, not directly in `<name>` | `<name>` is the deploy user's home and holds `.ssh`. Mixing them could copy the key into an image or let `git clean` delete it. |
| nginx configs in `/etc/nginx/conf.d` | nginx loads them as root, so they must not sit in a folder a less privileged user owns. A dangling symlink would also block reloads for every site. |
| `/srv/berth`, not `/var/www` | Web servers traditionally serve files from `/var/www`. A wrong root there could expose `.env` files and keys. |
| `COMPOSE_PROJECT_NAME` in every `.env` | Compose names things after the folder, and every checkout folder is called `repo`. Without it, projects would share containers and volumes. |
| Wildcard DNS, one certificate per project | No DNS token is needed on the server, and a leaked key affects only one site. |
| `gh repo deploy-key add` on the dev machine | It uses the existing GitHub login, so the server never holds a GitHub token. |
| Docker guides served over MCP | Every dev machine gets the version that matches the server's checks. |
| npm package `@receter/berth` wraps the Go binary | Our projects already use Node, so npm is the easiest install. Rewriting the checks in JavaScript would create a second set of rules that drifts. The plain name `berth` is taken on npm. |
| The provider's firewall, not UFW | Docker publishes ports past UFW, so UFW would not protect them. One firewall also means each port is opened in one place. Decided 2026-12-27. |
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
- nginx must be able to read `/var/lib/berth/acme`, while `state.db` in the same folder stays root only.

## Points to settle while building

- **DNS checks.** Settled in stage 2: `create` refuses a hostname that is not on a registered domain or does not resolve to this server. "This server" means an address on one of its network interfaces, which holds at DigitalOcean but not behind a provider's NAT.
- **Secrets before the first deploy.** The names come from `.env.example`, which needs a checkout. `deploy` therefore clones first, then asks for missing values in a terminal. Over MCP it stops and lists them.
- **Default nginx site.** Settled in stage 2: Berth always drops unknown names on port 443. On port 80 it does so only if no other site is the default there; otherwise `berth setup` explains the clash and how to remove Ubuntu's default site.
- **WireGuard address.** The MCP server listens only on the VPN address, so it must start after the interface is up and retry if it isn't.

## Moving an existing project to Berth

Done by hand over SSH; there is no `adopt` command. Expect downtime.

1. Stop the old app and copy its data somewhere safe. For SQLite, include the `-wal` and `-shm` files if they exist.
2. Remove the old nginx config, reload nginx, then remove the old certificate with `certbot delete --cert-name <hostname>`. Its renewal settings belong to the old setup.
3. Create and deploy the project with Berth.
4. In `/srv/berth/<name>/repo`, run `sudo docker compose stop`.
5. Delete the new, empty database files, including `-wal` and `-shm`, then copy the old ones into the `data` volume.
6. Set the owner to the user the container runs as. Otherwise SQLite often fails with a "readonly database" error.
7. Run `sudo docker compose start` and check the site.
8. Delete the old folder and volumes only once everything works. `docker compose down -v` deletes data, so don't use it before then.
