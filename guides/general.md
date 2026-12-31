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

## Deploy from a GitHub workflow

A workflow can deploy a deployment whenever its branch is pushed. It logs in with a remote-deploy key: an SSH key that can deploy this one deployment from the branch it already has, and do nothing else. Set this up once the deployment works.

1. On the dev machine, make a key for this deployment only, without a passphrase:

   ```
   ssh-keygen -t ed25519 -N "" -C "shop.example.com workflow" -f berth_deploy
   ```

2. Store the private key as a secret of the repo:

   ```
   gh secret set BERTH_DEPLOY_KEY --repo you/shop < berth_deploy
   ```

3. Ask the user to allow the public key on the server. No tool can do this, because it needs sudo there:

   ```
   sudo berth remote-deploy add shop.example.com 'ssh-ed25519 AAAA... shop.example.com workflow'
   ```

4. Delete `berth_deploy` and `berth_deploy.pub`. Never commit them.

5. Commit `.github/workflows/deploy.yml`. The address after `berth-deploy@` is the server's, the same one the MCP connection uses after `berth-mcp@`. Ask the user if you don't know it.

   ```yaml
   name: Deploy
   on:
     push:
       branches: [main]
   concurrency: deploy
   jobs:
     deploy:
       runs-on: ubuntu-latest
       steps:
         - name: Deploy with Berth
           env:
             BERTH_DEPLOY_KEY: ${{ secrets.BERTH_DEPLOY_KEY }}
           run: |
             install -m 600 /dev/null key
             echo "$BERTH_DEPLOY_KEY" > key
             ssh -i key -o StrictHostKeyChecking=accept-new berth-deploy@203.0.113.10
   ```

- `branches` must name the deployment's branch. The key deploys that branch, whatever the workflow asks for.
- The step prints the steps of the deploy and fails if the deploy fails. The deploy log stays on the server; `status` returns its last lines.
- `concurrency` makes runs wait for each other. Berth refuses a deploy while another one is running for the same deployment.
- To run tests first, put them in a job that this one `needs`.
- From then on `deployed_by_workflow` is true for the deployment. Leave its deploys to the workflow: `deploy` starts nothing for it unless `by_hand` is true.
