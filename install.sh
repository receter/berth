#!/usr/bin/env bash
# Installs or updates Berth on Ubuntu 24.04 or newer. Run it as root:
#
#   curl -fsSL https://raw.githubusercontent.com/receter/berth/main/install.sh | sudo bash
#
# To install a binary you built yourself instead of the latest release:
#
#   sudo BERTH_BINARY=./berth-linux-amd64 bash install.sh
#
# Arguments are passed on to "berth setup", for example an address for Let's
# Encrypt (with curl, write "sudo bash -s -- --email you@example.com"):
#
#   sudo bash install.sh --email you@example.com
#
# Running it again updates Berth. Config, projects and running apps are left
# alone. The script never changes SSH, firewall rules or existing nginx sites.
set -euo pipefail

REPO="receter/berth"
BIN="/usr/local/bin/berth"
tmp=""

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

main() {
  [ "$(id -u)" -eq 0 ] || fail "run this as root, for example with sudo"

  # 1. Ubuntu 24.04 or newer.
  [ -r /etc/os-release ] || fail "cannot tell which system this is: /etc/os-release is missing"
  # shellcheck disable=SC1091
  . /etc/os-release
  if [ "${ID:-}" != "ubuntu" ] || ! dpkg --compare-versions "${VERSION_ID:-0}" ge 24.04; then
    fail "Berth needs Ubuntu 24.04 or newer; this is ${PRETTY_NAME:-an unknown system}"
  fi

  # 2. Install what is missing. Docker comes from Ubuntu's own packages, so
  # no extra package source is added. A Docker that is already installed is
  # left as it is, and so is an nginx with its sites. WireGuard joins this
  # list with the feature that needs it.
  packages=()
  if ! command -v docker >/dev/null; then
    packages+=(docker.io docker-compose-v2 docker-buildx)
  else
    docker compose version >/dev/null 2>&1 ||
      fail "Docker is installed without the Compose plugin; install it, then run this again"
    docker buildx version >/dev/null 2>&1 ||
      fail "Docker is installed without the Buildx plugin; install it, then run this again"
  fi
  command -v nginx >/dev/null || packages+=(nginx)
  command -v certbot >/dev/null || packages+=(certbot)
  command -v git >/dev/null || packages+=(git)
  command -v ssh-keygen >/dev/null || packages+=(openssh-client)
  command -v curl >/dev/null || packages+=(curl ca-certificates)
  if [ "${#packages[@]}" -gt 0 ]; then
    echo "Installing: ${packages[*]}"
    export DEBIAN_FRONTEND=noninteractive
    apt-get update --quiet
    apt-get install --yes --quiet "${packages[@]}"
  fi
  systemctl enable --now --quiet docker

  # 3. Get the binary and check it.
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  if [ -n "${BERTH_BINARY:-}" ]; then
    [ -f "$BERTH_BINARY" ] || fail "BERTH_BINARY is set, but $BERTH_BINARY is not a file"
    cp "$BERTH_BINARY" "$tmp/berth"
  else
    case "$(uname -m)" in
      x86_64) arch="amd64" ;;
      aarch64) arch="arm64" ;;
      *) fail "there is no Berth release for $(uname -m) processors" ;;
    esac
    file="berth-linux-$arch"
    base="https://github.com/$REPO/releases/latest/download"
    echo "Downloading $file"
    curl -fsSL -o "$tmp/$file" "$base/$file" || fail "could not download $base/$file"
    curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || fail "could not download the checksums"
    (cd "$tmp" && grep " $file\$" checksums.txt | sha256sum --check --quiet -) ||
      fail "the download does not match its checksum; nothing was installed"
    mv "$tmp/$file" "$tmp/berth"
  fi
  chmod 755 "$tmp/berth"
  "$tmp/berth" version >/dev/null || fail "the binary does not run on this machine"

  # 4. Put it in place and hand over to "berth setup", which writes the
  # config and service and restarts the worker. Running apps are Docker
  # containers and keep running throughout. If the new version does not
  # start, the previous one comes back.
  previous=""
  if [ -x "$BIN" ]; then
    previous="$BIN.previous"
    cp -p "$BIN" "$previous"
  fi
  install -m 755 "$tmp/berth" "$BIN.new"
  mv -f "$BIN.new" "$BIN"
  if "$BIN" setup "$@"; then
    rm -f "$previous"
    return
  fi
  if [ -n "$previous" ]; then
    echo "install.sh: the new version did not start; restoring the previous one" >&2
    mv -f "$previous" "$BIN"
    "$BIN" setup >/dev/null ||
      fail "the previous version did not start either; see: journalctl -u berth-worker"
    fail "the update failed and the previous version is running again"
  fi
  fail "setup failed; fix the problem above and run this again"
}

# Everything runs from main, so a download that was cut short does nothing.
main "$@"
