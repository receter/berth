# Packaging a project for Berth

Berth deploys a GitHub repo to a server with Docker Compose and serves it at its own HTTPS URL. This guide says what every repo needs. The stack guides add a Dockerfile and other files for one kind of project.

The guides are advice: adapt them to the project. The repo rules below are enforced on every deploy and cannot be bypassed.

## What Berth does on a deploy

1. Fetches the deployment's branch.
2. Writes `APP_PORT` and `COMPOSE_PROJECT_NAME` to `.env` beside `compose.yml`, next to the secrets stored on the server.
3. Runs the repo rules.
4. Runs `docker compose build`, then `docker compose up -d --remove-orphans`.
5. Requests `http://127.0.0.1:<APP_PORT>/` for up to 60 seconds. Any status below 500 passes.
6. Points nginx at that port and gets a certificate for the URL.

## Repo rules

A deploy is refused unless all of these hold:

- `compose.yml` is in the root of the repo.
- Every published port is bound to `127.0.0.1`.
- Exactly one published port uses `${APP_PORT}`. That is the port nginx forwards to.
- No service uses `network_mode: host`.
- Every long-running service has `restart: unless-stopped` or `restart: always`.
- `.env` is not committed to git.
- `.dockerignore` lists `.env`.
- Every name in `.env.example` has a value on the server.

Check them on the dev machine before pushing. This needs Docker with the Compose plugin:

```
npx @receter/berth check .
```

The check reads `compose.yml` and the files around it. It does not start the app, so it also passes for an app that listens on the wrong port. Test that separately, as described below.

## compose.yml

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

- Inside the container the app listens on a fixed port on all interfaces, not only on `localhost`. The examples use 3000. For another port, change the number after `${APP_PORT}:`.
- `APP_PORT` is the port on the server, outside the container. The app must not read it, although `env_file` passes it in.
- Don't set `container_name` or a top-level `name`. Berth names each deployment's project, so that two deployments of one repo stay apart.
- Other services, such as a database or a queue, need no `ports` at all. The app reaches them by service name.

## Settings and secrets

- The app reads its settings from environment variables. `env_file: .env` passes them to the container.
- List every name the app needs in `.env.example`, each on a line such as `SESSION_SECRET=`, with a comment and without a real value. Berth refuses to deploy until each has a value on the server.
- Include `APP_PORT=3000` in `.env.example` for local use. On the server Berth sets it.
- Values are set on the server with the `set_env` tool or `berth env`. They can never be read back. Random secrets can be generated there.
- `set_env` only accepts names that `.env.example` lists, so every name the app needs must be in that file.
- Never commit `.env`, and never copy it into an image.
- A value that is needed while the image is built, such as a public `VITE_` variable, must be passed as a build argument in `compose.yml`. Anything built into a front end is public.

## Data

- Everything in the container is replaced on every deploy. Only named volumes are kept.
- Keep all files the app writes in one folder, such as `/app/data`, and mount a named volume there.
- Never write data into the checked-out repo, and don't use bind mounts for data.
- Removing a deployment deletes its volumes.

## The app

- Run as a non-root user. Create the data folder in the image and give it to that user, so that a new volume starts out writable.
- `/` must answer with a status below 500 within 60 seconds of the start. Run database migrations at start, before listening.
- Visitors arrive through nginx over HTTPS. The app sees plain HTTP from `127.0.0.1`, with the `X-Real-IP`, `X-Forwarded-For` and `X-Forwarded-Proto` headers set. For the visitor's address, use `X-Real-IP` or the last entry of `X-Forwarded-For`; earlier entries are whatever the visitor sent. WebSockets work. Uploads are limited to 50 MB.
- Write logs to standard output, and don't log secrets. Berth returns the last 200 lines and masks the values of `.env` that have 8 or more characters, but only as a safety net.
- Stop promptly on `SIGTERM`. With `init: true` in `compose.yml`, that needs no code.

## Test locally

```
cp .env.example .env
docker compose up --build -d
npx @receter/berth check .
```

Fill in the empty values in `.env` first if the app needs them to start. Then:

- Open `http://127.0.0.1:<APP_PORT>` and use the app. If it fails, read `docker compose logs`.
- Run `docker compose down`, then `docker compose up -d`, and check that the data is still there. `docker compose down -v` deletes it.

## Deploy

1. Commit `compose.yml`, the `Dockerfile`, `.dockerignore` and `.env.example`, and push.
2. Call `create_deployment` with the repo and the URL. Add the key it returns to the repo as a read-only deploy key. If the repo's owner is not allowed on the server yet, the call says so; only the user can change that there.
3. Call `deploy`, then `status` until the deploy has succeeded or failed. The first deploy fetches the code. If names from `.env.example` have no value yet, it stops and lists them.
4. Set those values with `set_env`, then deploy again.

## Bring data from an old server

Use this when the user moves a project to Berth and wants its data, such as an SQLite database or uploaded files, in the new deployment. You cannot do the steps on the Berth server yourself: they need sudo there, so prepare the commands and let the user run them.

Before you start:

- Deploy the project once, and check with `status` that it is up. The volume exists only after the first deploy.
- Read `compose.yml` for the name of the service and the folder where it mounts the volume. Below they are `app` and `/app/data`.
- Find out which files the old setup keeps and where. Ask the user if the repo does not say.
- Tell the user that the new site is down while the data is copied, and that the copy replaces what the new app has stored so far.

Then:

1. On the old server, stop the old app, so that its files no longer change. An SQLite database that is still open can have files ending in `-wal` and `-shm` beside it. They belong to it and move with it.
2. Copy the files to the user's home folder on the Berth server, for example with `scp`. If you have no SSH access to either server, give the user the command.
3. Give the user these commands for the Berth server, with the URL, the service, the file and the folder filled in:

   ```
   dir=/srv/berth/shop.example.com/repo
   sudo docker compose --project-directory $dir stop
   sudo docker compose --project-directory $dir cp ~/app.db app:/app/data/app.db
   sudo docker compose --project-directory $dir run --rm --no-deps --user root --entrypoint chown app --reference=/app/data /app/data/app.db
   sudo docker compose --project-directory $dir start
   ```

4. Wait until the user has run them, then check with `status` that the app is up, and with `logs` that it reads the data. Ask the user to look at the site.
5. Tell the user to delete the copies in the home folder, and to keep the old server's data until the new site has been checked.

About the commands:

- Only root can enter a deployment's folder, so `cd` there fails for the user. `--project-directory` points Compose at it instead.
- The app is stopped while its file is replaced, so that it cannot write to it.
- `docker compose cp` keeps the owner that the file has on the server. The `chown` line gives it to the owner of the data folder, which is the user the app runs as. Without it the app often cannot write, and SQLite reports a "readonly database".
- For a folder, use `chown -R`. For several files, repeat the `cp` and `chown` lines.
- If the old database has no `-wal` and `-shm` files, delete the ones that the new app has created, before the `start` line: `sudo docker compose --project-directory $dir run --rm --no-deps --user root --entrypoint rm app -f /app/data/app.db-wal /app/data/app.db-shm`
- Never suggest `docker compose down -v`. It deletes the volume.

## Deploy from a GitHub workflow

A workflow can deploy a deployment whenever its branch is pushed. It logs in with a remote-deploy key: an SSH key that can deploy this one deployment from the branch it already has, and do nothing else.

Follow these steps as they are written, with the same names and the same file. Every project then has the same setup, and the next person or agent knows where to look.

Before you start:

- The deployment exists and its last deploy succeeded. Take its URL, repo and branch from `list_deployments`. Don't assume the branch is `main`.
- Tell the user what changes: from then on, every push to that branch goes live by itself. Go on only if they want that.

1. Make a key for this deployment only, without a passphrase, in a new folder outside the repo, so that it cannot be committed:

   ```
   mktemp -d
   ssh-keygen -t ed25519 -N "" -C "shop.example.com workflow" -f <that folder>/berth_deploy
   ```

2. Store the private key as the secret `BERTH_DEPLOY_KEY` of the repo. Never print it:

   ```
   gh secret set BERTH_DEPLOY_KEY --repo you/shop < <that folder>/berth_deploy
   ```

3. Give the user this command, with the URL and the whole line of `berth_deploy.pub` filled in, and ask them to run it on the server. No tool can do this, because it needs sudo there:

   ```
   sudo berth remote-deploy add shop.example.com 'ssh-ed25519 AAAA... shop.example.com workflow'
   ```

   Wait until they have run it. Then call `status`: `deployed_by_workflow` must be true. Don't go on before it is.

4. Delete the folder with both halves of the key. GitHub and the server have what they need.

5. Get the server's host key from the dev machine, which already trusts the server through the MCP connection. Use the address of that connection, the part after `berth-mcp@`:

   ```
   ssh-keygen -F 203.0.113.10
   ```

   Take the line with `ssh-ed25519` and keep its last two words: `ssh-ed25519` and the key. If there is no such line, ask the user for the `BERTH_HOST_KEY` line that the command in step 3 printed on the server.

6. Add `.github/workflows/deploy.yml` with the branch, the URL, the host key and the address filled in. Change nothing else:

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

7. Commit the file and push it to the deployment's branch. That push starts the first run. Watch it with `gh run watch`, then call `status` and check that `running_commit` is the commit you pushed. Tell the user the result.

Why the workflow looks like this:

- **`branches`** names the deployment's branch. The key deploys that branch, whatever the workflow asks for, so a different branch here would only start deploys at the wrong time.
- **`concurrency`** makes runs for this deployment wait for each other. Berth refuses a deploy while another one is running for the same deployment, so two quick pushes would otherwise fail the second run.
- **`BERTH_HOST_KEY`** is the server's public host key. A new runner knows no host keys, so without this line it would trust whatever answers at that address. It is not a secret and belongs in the file. The `*` makes it apply whatever address the server is reached at.
- **No checkout step.** Berth fetches the code itself. The workflow only tells it to.
- **The deploy log is not printed**, because the workflow logs of a public repo are public. The run shows the steps and fails if the deploy fails. `status` returns the last lines of the log.

Variations:

- **The repo already has a workflow that tests pushes to this branch.** Add the `deploy` job to that workflow instead of a new file, with `needs:` naming the test job. If that workflow also runs for other branches or for pull requests, give the job `if: github.event_name == 'push' && github.ref == 'refs/heads/main'`, with the deployment's branch.
- **A second deployment of the same repo**, such as one of a `dev` branch, gets a key, a secret and a file of its own, with its branch in the names: `BERTH_DEPLOY_KEY_DEV` and `deploy-dev.yml`.

Afterwards:

- `deployed_by_workflow` is true for the deployment. Leave its deploys to the workflow: `deploy` starts nothing for it unless `by_hand` is true.
- If the server is rebuilt, the runs fail with "Host key verification failed". Repeat the steps then: the new server has another host key, and has lost the remote-deploy key.
