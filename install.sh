#!/usr/bin/env bash
# Installs or updates Berth on Ubuntu 24.04 or newer. Run it as root:
#
#   curl -fsSL https://raw.githubusercontent.com/receter/berth/main/install.sh | sudo bash
#
# Running it again updates Berth. Settings, deployments and running apps are
# left alone. The script never changes SSH, firewall rules or existing nginx sites.
# While a deploy is running it updates nothing, because the restart would
# stop that deploy halfway.
#
# To install a certain version instead of the latest, for example to go back:
#
#   curl -fsSL https://raw.githubusercontent.com/receter/berth/main/install.sh | sudo BERTH_VERSION=0.2.1 bash
#
# To install a binary you built yourself:
#
#   sudo BERTH_BINARY=./berth-linux-amd64 bash install.sh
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
  # left as it is, and so is an nginx with its sites.
  packages=()
  nginx_is_new=""
  if ! command -v docker >/dev/null; then
    packages+=(docker.io docker-compose-v2 docker-buildx)
  else
    docker compose version >/dev/null 2>&1 ||
      fail "Docker is installed without the Compose plugin; install it, then run this again"
    docker buildx version >/dev/null 2>&1 ||
      fail "Docker is installed without the Buildx plugin; install it, then run this again"
  fi
  if ! command -v nginx >/dev/null; then
    packages+=(nginx)
    nginx_is_new="yes"
  fi
  # Certbot comes from its snap, as its makers recommend. Ubuntu's package
  # stays at the version the release shipped with, while Let's Encrypt keeps
  # changing how certificates are renewed. A Certbot that is already there is
  # left as it is.
  certbot_is_new=""
  if ! command -v certbot >/dev/null; then
    certbot_is_new="yes"
    command -v snap >/dev/null || packages+=(snapd)
  fi
  command -v git >/dev/null || packages+=(git)
  command -v ssh-keygen >/dev/null || packages+=(openssh-client)
  command -v curl >/dev/null || packages+=(curl ca-certificates)
  if [ "${#packages[@]}" -gt 0 ]; then
    echo "Installing: ${packages[*]}"
    export DEBIAN_FRONTEND=noninteractive
    # Another apt run may hold the lock, above all during a first boot.
    apt-get -o DPkg::Lock::Timeout=600 update --quiet
    apt-get -o DPkg::Lock::Timeout=600 install --yes --quiet "${packages[@]}"
  fi
  if [ -n "$certbot_is_new" ]; then
    echo "Installing: certbot (snap)"
    # On a first boot, snapd may still be setting itself up.
    snap wait system seed.loaded
    snap install --classic certbot
  fi
  # The worker is a service and does not have /snap/bin in its PATH.
  if [ -x /snap/bin/certbot ] && [ ! -e /usr/bin/certbot ] && [ ! -e /usr/local/bin/certbot ]; then
    ln -s /snap/bin/certbot /usr/local/bin/certbot
  fi
  systemctl enable --now --quiet docker
  # Ubuntu enables a welcome page with nginx that answers every hostname on
  # port 80. If nginx was installed just now, that page is nobody's site, and
  # removing it lets Berth drop requests for unknown hostnames instead.
  if [ -n "$nginx_is_new" ]; then
    rm -f /etc/nginx/sites-enabled/default
  fi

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
    if [ -n "${BERTH_VERSION:-}" ]; then
      [[ "$BERTH_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] ||
        fail "BERTH_VERSION must be a version such as 0.2.1, not \"$BERTH_VERSION\""
      base="https://github.com/$REPO/releases/download/v$BERTH_VERSION"
    fi
    echo "Downloading $file"
    curl -fsSL -o "$tmp/$file" "$base/$file" || fail "could not download $base/$file"
    curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || fail "could not download the checksums"
    (cd "$tmp" && grep " $file\$" checksums.txt | sha256sum --check --quiet -) ||
      fail "the download does not match its checksum; nothing was installed"
    mv "$tmp/$file" "$tmp/berth"
  fi
  chmod 755 "$tmp/berth"
  new="$("$tmp/berth" version)" || fail "the binary does not run on this machine"
  new="${new#berth }"
  old=""
  if [ -x "$BIN" ]; then
    old="$("$BIN" version 2>/dev/null || true)"
    old="${old#berth }"
  fi
  if [ -z "$old" ]; then
    echo "Installing Berth $new"
  elif [ "$old" = "$new" ]; then
    echo "Berth $new is already installed; setting it up again"
  else
    echo "Updating Berth $old to $new"
    echo "What changed: https://github.com/$REPO/releases"
  fi

  # 4. Put it in place and hand over to "berth setup", which writes the
  # service and restarts the worker. Running apps are Docker
  # containers and keep running throughout. If the new version does not
  # start, the previous one comes back.
  previous=""
  if [ -x "$BIN" ]; then
    previous="$BIN.previous"
    cp -p "$BIN" "$previous"
  fi
  install -m 755 "$tmp/berth" "$BIN.new"
  mv -f "$BIN.new" "$BIN"
  status=0
  "$BIN" setup || status=$?
  if [ "$status" -eq 0 ]; then
    rm -f "$previous"
    return
  fi
  # Exit code 3: a deploy is running, and setup has said so. It changed
  # nothing, so the previous version goes back without a restart.
  if [ "$status" -eq 3 ] && [ -n "$previous" ]; then
    mv -f "$previous" "$BIN"
    fail "nothing was updated"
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
