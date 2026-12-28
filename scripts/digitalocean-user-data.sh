#!/bin/bash
# First-boot setup for a new DigitalOcean droplet running Ubuntu 24.04.
#
# Paste this file into "User data" (under Advanced Options) when you create
# the droplet, or pass it with:
#
#   doctl compute droplet create ... --user-data-file scripts/digitalocean-user-data.sh
#
# Create the droplet with an SSH key, not a password. The script runs once as
# root, takes a few minutes and ends with a reboot. Afterwards, log in with
# the same key as ADMIN_USER. Its output is in /var/log/cloud-init-output.log.
#
# It prepares the server only. It does not install Berth; install.sh does.
# It does not set up a firewall either: attach a DigitalOcean Cloud Firewall
# to the droplet instead, as the README describes.
set -euo pipefail

# The admin user you log in as. It gets sudo. Don't pick "berth-git" or
# "berth-mcp": Berth creates those for itself.
ADMIN_USER="ops"

export DEBIAN_FRONTEND=noninteractive
apt_get() {
  # Another apt run may hold the lock during the first boot, so wait for it.
  apt-get -o DPkg::Lock::Timeout=600 "$@"
}

# Stop before anything is locked down if there is no key to log in with.
if [ ! -s /root/.ssh/authorized_keys ]; then
  echo "user-data: root has no SSH key. Create the droplet with an SSH key." >&2
  exit 1
fi

echo "user-data: 1. creating the user $ADMIN_USER"
if ! id "$ADMIN_USER" >/dev/null 2>&1; then
  adduser --disabled-password --gecos "" "$ADMIN_USER"
fi
usermod -aG sudo "$ADMIN_USER"
install -d -m 700 -o "$ADMIN_USER" -g "$ADMIN_USER" "/home/$ADMIN_USER/.ssh"
install -m 600 -o "$ADMIN_USER" -g "$ADMIN_USER" /root/.ssh/authorized_keys "/home/$ADMIN_USER/.ssh/authorized_keys"
# The user has no password, so sudo must not ask for one. The SSH key is the
# only way in, for this user as for root.
sudoers="$(mktemp)"
echo "$ADMIN_USER ALL=(ALL) NOPASSWD:ALL" >"$sudoers"
visudo -cf "$sudoers" >/dev/null
install -m 440 "$sudoers" /etc/sudoers.d/90-admin-user
rm -f "$sudoers"

echo "user-data: 2. disabling SSH password logins"
# sshd uses the first value it reads, and this file sorts before the others.
ssh_conf="/etc/ssh/sshd_config.d/00-no-passwords.conf"
echo "PasswordAuthentication no" >"$ssh_conf"
if ! sshd -t; then
  rm -f "$ssh_conf"
  echo "user-data: sshd rejected the new setting; it was removed again" >&2
  exit 1
fi
systemctl try-reload-or-restart ssh

echo "user-data: 3. updating system packages"
apt_get update --quiet
# --with-new-pkgs makes this the same as "apt upgrade", which also installs
# new kernels. Changed config files keep the installed version.
apt_get upgrade --yes --quiet --with-new-pkgs \
  -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold

echo "user-data: done; rebooting in one minute"
# The delay lets cloud-init finish and record that this script has run.
shutdown -r +1 "Rebooting after first-boot setup"
