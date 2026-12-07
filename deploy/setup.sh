#!/usr/bin/env bash
# Run on the VM (Ubuntu) after copying sfu, web/ and the deploy/ files to ~/sfu-upload.
# Usage: sudo ./setup.sh YOURNAME.duckdns.org
set -euo pipefail
domain="${1:?usage: setup.sh DOMAIN}"
up="$(dirname "$(readlink -f "$0")")/.."

apt-get update
apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl gpg
curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/gpg.key | gpg --dearmor --yes -o /usr/share/keyrings/caddy.gpg
curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt > /etc/apt/sources.list.d/caddy.list
sed -i 's#^deb #deb [signed-by=/usr/share/keyrings/caddy.gpg] #' /etc/apt/sources.list.d/caddy.list
apt-get update && apt-get install -y caddy

id sfu >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin sfu
install -d /opt/sfu
install -m 755 "$up/sfu" /opt/sfu/sfu
rm -rf /opt/sfu/web && cp -r "$up/web" /opt/sfu/web

if [ ! -f /etc/sfu.env ]; then
  public_ip="$(curl -s https://api.ipify.org)"
  secret="$(head -c 24 /dev/urandom | base64 | tr -d '/+=' | head -c 32)"
  umask 077
  printf 'SFU_ROOM_SECRET=%s\nPUBLIC_IP=%s\n' "$secret" "$public_ip" > /etc/sfu.env
  echo "created /etc/sfu.env (secret stays on the server; read it with: sudo cat /etc/sfu.env)"
fi
install -m 644 "$up/deploy/sfu.service" /etc/systemd/system/sfu.service
sed "s/YOURNAME.duckdns.org/$domain/" "$up/deploy/Caddyfile" > /etc/caddy/Caddyfile

# Oracle Ubuntu images ship iptables rules that reject everything but SSH. Open web and media ports.
for rule in "-p tcp --dport 80" "-p tcp --dport 443" "-p udp --dport 50000:50100"; do
  iptables -C INPUT $rule -j ACCEPT 2>/dev/null || iptables -I INPUT 5 $rule -j ACCEPT
done
apt-get install -y iptables-persistent >/dev/null 2>&1 || true
netfilter-persistent save 2>/dev/null || true

systemctl daemon-reload
systemctl enable --now sfu
systemctl restart caddy
sleep 2
systemctl --no-pager --lines=0 status sfu caddy | grep -E "Active|Loaded" || true
echo "done: https://$domain/simulcast-grid.html?room=demo&token=..."
