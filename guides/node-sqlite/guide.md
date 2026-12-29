# node-sqlite: a Vite front end with a Node backend and SQLite

For a project where one Node process serves both the API and the built front end, and keeps its data in a SQLite file. Read the general guide first.

## Files

Copy these into the root of the repo and adapt them:

| Template | Save as |
| --- | --- |
| `Dockerfile` | `Dockerfile` |
| `compose.yml` | `compose.yml` |
| `dockerignore` | `.dockerignore` |

Keep the first line of each, `# berth: node-sqlite v1`. It shows which version of the template a project started from.

Also add `.env.example`:

```
# Berth sets APP_PORT itself. Locally, pick any free port.
APP_PORT=3000
```

Add the names of the app's own settings below that, without values.

## What the templates expect

Change the template or the project where they differ.

- `npm run build` builds the front end into `dist/`.
- The server's code is in `server/`, starts with `node server/index.js`, and needs no build step. For TypeScript, compile it in the build stage and copy the result instead.
- `package-lock.json` is committed. `npm ci` needs it.
- Packages the server needs at run time are in `dependencies`. Vite and other build tools are in `devDependencies`, which the image leaves out.
- The Node version in both `FROM` lines matches the one the project is developed with.

## What the app must do

- Listen on port 3000 on all interfaces: `server.listen(3000)`, not `server.listen(3000, 'localhost')`.
- Serve the files in `dist/`, and for a single-page app answer unknown paths with `dist/index.html`. In development Vite serves the front end; in the container nothing else does.
- Open the database in the data folder. Take the folder from an environment variable such as `DATA_DIR`, with `./data` as the default. In the container that is `/app/data`, where the volume is mounted, so nothing needs to be set on the server.
- Create tables and run migrations at start, before listening.
- Switch SQLite to write-ahead logging with `PRAGMA journal_mode = WAL`. Uploaded files, if any, also belong in the data folder.

## SQLite packages

- `node:sqlite` is part of Node and needs nothing installed.
- `better-sqlite3` gets a ready-made binary from its install script during `npm ci`. That works in `node:24-slim` as it is. Newer versions of npm run such a script only if the project allows it: run `npm install-scripts approve better-sqlite3` and commit the change to `package.json`.
- If a package has to be compiled, add this line to the build stage before `npm ci`: `RUN apt-get update && apt-get install -y --no-install-recommends python3 make g++`. The run stage stays as it is.

## Check

```
cp .env.example .env
docker compose up --build
```

- `http://127.0.0.1:3000` shows the front end, and the API answers.
- After `docker compose down` and `docker compose up`, the data is still there. `docker compose down -v` deletes it.
- `docker compose exec app id` shows the user `node`, not `root`.
- `npx @receter/berth check .` passes.
