#!/usr/bin/env bash
# Builds everything a release consists of, into dist/:
#
#   berth-linux-amd64, berth-linux-arm64, checksums.txt   for the GitHub release,
#                                                         which install.sh downloads
#   npm/berth-<os>-<cpu>                                  one npm package per platform
#   npm/berth                                             the npm package people install
#
# Usage: scripts/build-release.sh <version>      for example 0.1.0
#
# It needs Go and Node, and publishes nothing.
set -euo pipefail

version="${1:-}"
# Only plain versions. One with a suffix, such as 0.2.0-rc.1, would still
# become the "latest" release on GitHub, which install.sh installs.
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "usage: scripts/build-release.sh <version>, such as 0.1.0" >&2
  exit 1
fi

cd "$(dirname "$0")/.."
rm -rf dist/npm
mkdir -p dist/npm

# Go's names for a platform, then npm's.
targets="
linux/amd64/linux/x64
linux/arm64/linux/arm64
darwin/amd64/darwin/x64
darwin/arm64/darwin/arm64
windows/amd64/win32/x64
"

for target in $targets; do
  IFS=/ read -r goos goarch os cpu <<<"$target"
  package="dist/npm/berth-$os-$cpu"
  file="berth"
  if [ "$goos" = "windows" ]; then
    file="berth.exe"
  fi
  echo "Building $os $cpu"
  mkdir -p "$package/bin"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$package/bin/$file" .
  cp LICENSE "$package/"
  cat >"$package/package.json" <<JSON
{
  "name": "@receter/berth-$os-$cpu",
  "version": "$version",
  "description": "The Berth program for $os on $cpu. Install @receter/berth instead.",
  "license": "MIT",
  "repository": {
    "type": "git",
    "url": "git+https://github.com/receter/berth.git"
  },
  "homepage": "https://github.com/receter/berth#readme",
  "os": ["$os"],
  "cpu": ["$cpu"],
  "files": ["bin"]
}
JSON
  cat >"$package/README.md" <<TEXT
# @receter/berth-$os-$cpu

The Berth program for $os on $cpu. Don't install this package yourself: install
[@receter/berth](https://www.npmjs.com/package/@receter/berth), which picks the
right one.
TEXT
done

# The server binaries, under the names install.sh asks for.
cp dist/npm/berth-linux-x64/bin/berth dist/berth-linux-amd64
cp dist/npm/berth-linux-arm64/bin/berth dist/berth-linux-arm64
(cd dist && sha256sum berth-linux-amd64 berth-linux-arm64 >checksums.txt)

# The main package, with this version for itself and for each platform package.
cp -R npm/berth dist/npm/berth
cp LICENSE dist/npm/berth/
BERTH_VERSION="$version" node -e '
  const fs = require("node:fs");
  const path = "dist/npm/berth/package.json";
  const pkg = JSON.parse(fs.readFileSync(path, "utf8"));
  pkg.version = process.env.BERTH_VERSION;
  for (const name of Object.keys(pkg.optionalDependencies)) {
    if (!fs.existsSync("dist/npm/" + name.replace("@receter/", "") + "/package.json")) {
      throw new Error(name + " is an optional dependency, but was not built");
    }
    pkg.optionalDependencies[name] = process.env.BERTH_VERSION;
  }
  fs.writeFileSync(path, JSON.stringify(pkg, null, 2) + "\n");
'
built="$(find dist/npm -mindepth 1 -maxdepth 1 -type d | wc -l)"
if [ "$built" -ne 6 ]; then
  echo "expected 6 npm packages in dist/npm, found $built" >&2
  exit 1
fi

echo "Built version $version in dist/"
