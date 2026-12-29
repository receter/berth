#!/usr/bin/env bash
# Publishes the npm packages that scripts/build-release.sh put in dist/npm:
# first one per platform, then the main package that depends on them.
#
# A version that is already on npm is skipped, so a release that stopped
# halfway can be run again.
#
# In GitHub Actions this needs no token: npm recognises the workflow as a
# trusted publisher. By hand, run "npm login" first.
set -euo pipefail

cd "$(dirname "$0")/../dist/npm"

publish() {
  local dir="$1" name version
  name="$(node -p 'require(process.argv[1]).name' "$PWD/$dir/package.json")"
  version="$(node -p 'require(process.argv[1]).version' "$PWD/$dir/package.json")"
  if [ "$(npm view "$name@$version" version 2>/dev/null)" = "$version" ]; then
    echo "$name $version is already on npm"
    return
  fi
  echo "Publishing $name $version"
  (cd "$dir" && npm publish --access public)
}

for dir in berth-*; do
  publish "$dir"
done
publish berth
