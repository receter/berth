# Berth

Berth deploys trusted Docker Compose projects from GitHub to your own server, each at its own HTTPS URL. See [github.com/receter/berth](https://github.com/receter/berth).

This package runs the `berth` command line on a dev machine. Two commands are useful there:

```
npx @receter/berth check .
npx @receter/berth guide
```

- `check` runs the rules a repo must follow before the server will deploy it. It needs Docker with the Compose plugin.
- `guide` prints Berth's advice on packaging a project, and `guide node-sqlite` adds template files for a Vite front end with a Node and SQLite backend.

The commands that manage deployments work only on the server.

The package holds no JavaScript beyond a small launcher. The program itself is a single binary, installed as an optional dependency for your operating system and processor. Nothing runs at install time.
