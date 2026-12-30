#!/bin/bash
# First-boot setup for a new DigitalOcean droplet running Ubuntu 24.04. It
# turns a new droplet into a server that is ready for "berth deploy":
#
#   1. creates an admin user with sudo, who logs in with your SSH key
#   2. switches off SSH logins with a password, and as root
#   3. installs all system updates
#   4. installs Berth, with Docker, nginx and Certbot
#   5. reboots, so that a new kernel is in use
#
# Paste this file into "User data" (under Advanced Options) when you create
# the droplet, or pass it with:
#
#   doctl compute droplet create ... --user-data-file scripts/digitalocean-user-data.sh
#
# Create the droplet with an SSH key, not a password. The script runs once as
# root and takes a few minutes. Afterwards, log in with the same key as
# ADMIN_USER; root can no longer log in. Its output is in
# /var/log/cloud-init-output.log.
#
# It does not set up a firewall: attach a DigitalOcean Cloud Firewall to the
# droplet instead, as the README describes. UFW would not protect the ports
# that Docker publishes.
#
# ADMIN_USER can use sudo without a password at first. Set one after the first
# login, as the README describes under "Give ops a password".
#
# On a droplet that was created without it, run it once by hand as root. Your
# session stays open, but the next login must be as ADMIN_USER:
#
#   bash digitalocean-user-data.sh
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
# The user has no password yet, so sudo must not ask for one. The README says
# how to set a password after the first login and remove this rule again.
sudoers="$(mktemp)"
echo "$ADMIN_USER ALL=(ALL) NOPASSWD:ALL" >"$sudoers"
visudo -cf "$sudoers" >/dev/null
install -m 440 "$sudoers" /etc/sudoers.d/90-admin-user
rm -f "$sudoers"

echo "user-data: 2. disabling SSH logins with a password, and as root"
# Root is only closed once the admin user has a key to log in with.
if [ ! -s "/home/$ADMIN_USER/.ssh/authorized_keys" ]; then
  echo "user-data: $ADMIN_USER has no SSH key; SSH was left as it is" >&2
  exit 1
fi
# sshd uses the first value it reads, and this file sorts before the others.
# To let root log in again, delete the second line and reload ssh.
ssh_conf="/etc/ssh/sshd_config.d/00-logins.conf"
printf 'PasswordAuthentication no\nPermitRootLogin no\n' >"$ssh_conf"
# Ubuntu starts sshd at the first connection, and only then creates this
# folder. On a first boot it is missing, and "sshd -t" fails without it.
install -d -m 755 /run/sshd
if ! sshd -t; then
  rm -f "$ssh_conf"
  echo "user-data: sshd rejected the new settings; they were removed again" >&2
  exit 1
fi
systemctl try-reload-or-restart ssh

echo "user-data: 3. updating system packages"
apt_get update --quiet
# --with-new-pkgs makes this the same as "apt upgrade", which also installs
# new kernels. Changed config files keep the installed version.
apt_get upgrade --yes --quiet --with-new-pkgs \
  -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold

echo "user-data: 4. installing Berth"
# The same script as in the README. It installs Docker, nginx and Certbot,
# removes the welcome page that Ubuntu enables with nginx, and starts Berth.
# If it fails, the server is still set up; run the command from the README.
installer="$(mktemp)"
if curl -fsSL --retry 3 -o "$installer" https://raw.githubusercontent.com/receter/berth/main/install.sh &&
  bash "$installer"; then
  echo "user-data: Berth is installed"
else
  echo "user-data: Berth could NOT be installed; log in and run the install command from the README" >&2
fi
rm -f "$installer"

echo "user-data: done; rebooting in one minute. Log in as $ADMIN_USER after that"
# The delay lets cloud-init finish and record that this script has run. Until
# the reboot, Ubuntu refuses new logins of everyone but root.
shutdown -r +1 "Rebooting after first-boot setup"
