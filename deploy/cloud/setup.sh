#!/usr/bin/env bash
# Runs on the Ubuntu VM; deploy.ps1 uploads this folder and starts it. Safe to run again: secrets and
# the database are kept, the program is replaced and restarted.
set -euo pipefail
domain="${1:?usage: setup.sh DOMAIN [WEB_ORIGINS] [GROUP_CALLS on|off] [TCP_MEDIA_PORT, 0 for off] [E2EE_CALLS on|off]}"
here="$(dirname "$(readlink -f "$0")")"
export DEBIAN_FRONTEND=noninteractive

# The free AMD micro VM has 1 GB and no swap: installing packages can then run out of memory.
if [ "$(awk '/MemTotal/ {print $2}' /proc/meminfo)" -lt 2000000 ] && [ -z "$(swapon --show)" ]; then
  fallocate -l 2G /swapfile
  chmod 600 /swapfile
  mkswap /swapfile
  swapon /swapfile
  grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >>/etc/fstab
fi

echo "iptables-persistent iptables-persistent/autosave_v4 boolean true" | debconf-set-selections
echo "iptables-persistent iptables-persistent/autosave_v6 boolean true" | debconf-set-selections
apt-get update -q
apt-get install -y -q postgresql curl gpg openssl iptables-persistent

if ! command -v caddy >/dev/null; then
  curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/gpg.key |
    gpg --dearmor --yes -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt >/etc/apt/sources.list.d/caddy-stable.list
  apt-get update -q
  apt-get install -y -q caddy
fi

id callapp >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin callapp

systemctl enable --now postgresql
# The secrets are made on this machine and never leave it. echo is built into bash, so the database
# password does not appear in the process list.
if [ ! -f /etc/call-app.env ]; then
  password="$(openssl rand -hex 32)"
  sudo -u postgres psql -tAc "SELECT 1 FROM pg_roles WHERE rolname = 'calllab'" | grep -q 1 ||
    sudo -u postgres psql -q -v ON_ERROR_STOP=1 -c "CREATE ROLE calllab LOGIN"
  echo "ALTER ROLE calllab PASSWORD '$password'" | sudo -u postgres psql -q -v ON_ERROR_STOP=1
  sudo -u postgres psql -tAc "SELECT 1 FROM pg_database WHERE datname = 'calllab'" | grep -q 1 ||
    sudo -u postgres createdb --owner=calllab calllab
  (
    umask 077
    {
      echo "CALL_DATABASE_URL=postgres://calllab:$password@127.0.0.1:5432/calllab?sslmode=disable"
      echo "CALL_JWT_SECRET=$(openssl rand -hex 32)"
      echo "SFU_ROOM_SECRET=$(openssl rand -hex 32)"
    } >/etc/call-app.env.new
  )
  mv /etc/call-app.env.new /etc/call-app.env
fi

public_ip="$(curl -4 -sSf --max-time 10 https://api.ipify.org)"
# Web pages (besides this server's own address) allowed to open the events socket. Left out, the old list stays.
web_origins="${2:-}"
if [ -z "$web_origins" ] && [ -f /etc/call-app.net ]; then
  web_origins="$(sed -n 's/^WEB_ORIGINS=//p' /etc/call-app.net)"
fi
# Group calls stay as they were unless told otherwise, and start off. Join links point at the first web page.
old() { [ -f /etc/call-app.net ] && sed -n "s/^$1=//p" /etc/call-app.net || true; }
group_calls="${3:-$(old GROUP_CALLS)}"
max_people="$(old ADMISSION_MAX_PEOPLE)"
public_web_url="${web_origins%%,*}"
tcp_port="${4:-$(old TCP_MEDIA_PORT)}"
tcp_port="${tcp_port:-0}"
e2ee_calls="${5:-$(old E2EE_CALLS)}"
printf 'DOMAIN=%s\nPUBLIC_IP=%s\nWEB_ORIGINS=%s\nGROUP_CALLS=%s\nADMISSION_MAX_PEOPLE=%s\nGROUP_MIN_APP_VERSION=1.1.0\nPUBLIC_WEB_URL=%s\nTCP_MEDIA_PORT=%s\nE2EE_CALLS=%s\n' \
  "$domain" "$public_ip" "$web_origins" "${group_calls:-off}" "${max_people:-30}" "${public_web_url:-https://$domain}" "$tcp_port" "${e2ee_calls:-off}" >/etc/call-app.net

install -d -m 755 /opt/call-app
install -d -m 750 -o callapp -g callapp /opt/call-app/db
install -m 755 "$here/api" /opt/call-app/api
if [ -f "$here/firebase-key.json" ]; then
  install -m 400 -o callapp -g callapp "$here/firebase-key.json" /opt/call-app/db/firebase-key.json
fi
install -m 644 "$here/call-app.service" /etc/systemd/system/call-app.service
sed "s/CALL_DOMAIN/$domain/" "$here/Caddyfile" >/etc/caddy/Caddyfile

# Oracle's Ubuntu images reject everything except SSH, whatever the cloud firewall allows.
for rule in "-p tcp --dport 80" "-p tcp --dport 443" "-p udp --dport 50000:50100"; do
  iptables -C INPUT $rule -j ACCEPT 2>/dev/null || iptables -I INPUT $rule -j ACCEPT
done
if [ "$tcp_port" != 0 ]; then
  iptables -C INPUT -p tcp --dport "$tcp_port" -j ACCEPT 2>/dev/null || iptables -I INPUT -p tcp --dport "$tcp_port" -j ACCEPT
  echo "TCP media is on port $tcp_port. It also needs an ingress rule for that TCP port in the Oracle console."
fi
netfilter-persistent save

systemctl daemon-reload
systemctl enable call-app caddy
systemctl restart call-app caddy

# The upload held a copy of the Firebase key.
rm -f "$here/firebase-key.json"

for _ in $(seq 20); do
  # An unsigned request must be refused: that proves the program is up and checking logins.
  if [ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8099/v1/connections)" = 401 ]; then
    echo "call-app is running. Next: open https://$domain/v1/connections (expect: not signed in)"
    exit 0
  fi
  sleep 1
done
echo "call-app did not answer. Its log:" >&2
journalctl -u call-app -n 30 --no-pager >&2
exit 1
