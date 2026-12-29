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

- Inside the container the app listens on a fixed port, here 3000, on all interfaces (`0.0.0.0`), not on `localhost`.
- Don't set `container_name` or a top-level `name`. Berth names each deployment's project, so that two deployments of one repo stay apart.
- Other services, such as a database or a queue, need no `ports` at all. The app reaches them by service name.

## Settings and secrets

- The app reads its settings from environment variables. `env_file: .env` passes them to the container.
- List every name the app needs in `.env.example`, with a comment and without real values. Berth refuses to deploy until each has a value on the server.
- Include `APP_PORT=3000` in `.env.example` for local use. On the server Berth sets it.
- Values are set on the server with the `set_env` tool or `berth env`. They can never be read back. Random secrets can be generated there.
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
- Visitors arrive through nginx over HTTPS. The app sees plain HTTP from `127.0.0.1`, with the `X-Forwarded-For` and `X-Forwarded-Proto` headers set. WebSockets work. Uploads are limited to 50 MB.
- Write logs to standard output. Berth returns the last 200 lines, with secrets of 8 or more characters masked.
- Stop promptly on `SIGTERM`. With `init: true` in `compose.yml`, that needs no code.

## Test locally

```
cp .env.example .env
docker compose up --build
npx @receter/berth check .
```

Open `http://127.0.0.1:3000`, then stop and start the app again and check that the data is still there.

## Deploy

1. Commit `compose.yml`, the `Dockerfile`, `.dockerignore` and `.env.example`, and push.
2. Call `create_deployment` with the repo and the URL. Add the key it returns to the repo as a read-only deploy key.
3. Set the values named in `.env.example` with `set_env`.
4. Call `deploy`, then `status` until the deploy has succeeded or failed.
