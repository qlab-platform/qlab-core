#!/bin/bash
set -euo pipefail
umask 077
export DEBIAN_FRONTEND=noninteractive
[[ $(id -u) == 0 && $1 =~ ^[A-Za-z0-9+/]{43}=$ ]]
. /etc/os-release
[[ $ID == ubuntu || $ID == debian ]]
install -d -m700 /etc/qlab-gateway
cd /etc/qlab-gateway
exec 9>lock
flock -n 9
if [[ -f owner ]]; then
  [[ $(cat owner) == "$1" ]] || { echo "different QLab owner" >&2; exit 1; }
else
  [[ ! -e /etc/wireguard/qlab0.conf && ! -e /etc/systemd/system/qlab-edge.service ]]
  if ss -H -ltn '( sport = :80 or sport = :443 )' | grep -q . || ss -H -lun 'sport = :51820' | grep -q .; then
    echo "TCP 80/443 or UDP 51820 in use" >&2; exit 1
  fi
  if ip -4 route show table all match 10.77.0.1 | grep -v '^default' | grep -q .; then
    echo "10.77.0.1 already routed" >&2; exit 1
  fi
  echo "$1" >owner
fi
if ! (command -v wg-quick && command -v haproxy && command -v nft && command -v python3) >/dev/null; then
  apt-get update -qq >&2
  apt-get install -y --no-install-recommends wireguard-tools haproxy nftables python3 >&2
fi
[[ -s private ]] || wg genkey >private
cat >qlab0.conf <<WG
[Interface]
Address = 10.77.0.2/32
ListenPort = 51820
MTU = 1280
PrivateKey = $(cat private)

[Peer]
PublicKey = $1
AllowedIPs = 10.77.0.1/32
WG
cat >filter.nft <<'NFT'
add table inet qlab_edge
flush table inet qlab_edge
table inet qlab_edge {
 chain in {
  type filter hook input priority -10; policy accept;
  iifname != "qlab0" ip daddr 10.77.0.2 drop
  iifname "qlab0" ct state established,related accept
  iifname "qlab0" ip saddr 10.77.0.1 tcp dport { 9443, 9100 } accept
  iifname "qlab0" drop
 }
 chain forward {
  type filter hook forward priority -10; policy accept;
  iifname "qlab0" drop
  oifname "qlab0" drop
 }
}
NFT
nft -c -f filter.nft
cat >/etc/systemd/system/qlab-filter.service <<'FILTER'
[Unit]
Before=wg-quick@qlab0.service
After=nftables.service
[Service]
Type=oneshot
RemainAfterExit=true
ExecStart=/usr/sbin/nft -f /etc/qlab-gateway/filter.nft
FILTER
install -d /etc/systemd/system/wg-quick@qlab0.service.d
printf '[Unit]\nRequires=qlab-filter.service\nAfter=qlab-filter.service\n' >/etc/systemd/system/wg-quick@qlab0.service.d/filter.conf
cat >haproxy.cfg <<'HA'
global
  maxconn 4096
  user haproxy
  group haproxy
  stats socket /run/qlab-edge/stats mode 660 group haproxy level user
defaults
  mode tcp
  timeout connect 5s
  timeout client 5m
  timeout server 5m
  timeout tunnel 1h
listen acme
  bind 10.77.0.2:9443
  server directory acme-v02.api.letsencrypt.org:443 resolve-prefer ipv4
listen http
  bind 0.0.0.0:80
  server cluster 10.77.0.1:80 send-proxy-v2
listen https
  bind 0.0.0.0:443
  server cluster 10.77.0.1:443 send-proxy-v2
HA
haproxy -c -f haproxy.cfg >&2
cat >edge.service <<'UNIT'
[Unit]
After=network-online.target wg-quick@qlab0.service
Requires=wg-quick@qlab0.service
[Service]
RuntimeDirectory=qlab-edge
ExecStart=/usr/sbin/haproxy -W -db -f /etc/qlab-gateway/haproxy.cfg
Restart=on-failure
NoNewPrivileges=true
ProtectHome=true
ProtectSystem=strict
PrivateTmp=true
[Install]
WantedBy=multi-user.target
UNIT
install -m600 qlab0.conf /etc/wireguard/qlab0.conf
install -m644 edge.service /etc/systemd/system/qlab-edge.service
# The exporter listens exclusively on the WireGuard interface and can read
# only the user-level HAProxy stats socket. No HAProxy management API.
install -d -m755 /usr/local/lib/qlab
cat >/usr/local/lib/qlab/metrics.py <<'PY'
import json, os, socket, socketserver

class Stats(socketserver.StreamRequestHandler):
    def handle(self):
        if self.client_address[0] != "10.77.0.1":
            return
        with open("/proc/stat") as f:
            cpu = list(map(int, f.readline().split()[1:9]))
        with open("/proc/meminfo") as f:
            mem = {l.split(":")[0]: int(l.split()[1])*1024 for l in f}
        disk = os.statvfs("/")
        data = {"cpu_ticks": sum(cpu), "idle_ticks": cpu[3]+cpu[4],
                "ram_used": mem["MemTotal"]-mem["MemAvailable"],
                "ram_total": mem["MemTotal"],
                "disk_free": disk.f_bavail*disk.f_frsize,
                "disk_total": disk.f_blocks*disk.f_frsize}
        with socket.socket(socket.AF_UNIX) as s:
            s.settimeout(1)
            s.connect("/run/qlab-edge/stats")
            s.sendall(b"show info\n")
            for line in s.makefile():
                if line.startswith("CurrConns:"):
                    data["connections"] = int(line.split()[1])
                    break
        self.wfile.write(json.dumps(data).encode()+b"\n")

socketserver.TCPServer.allow_reuse_address=True
socketserver.TCPServer(("10.77.0.2", 9100),Stats).serve_forever()
PY
chmod 644 /usr/local/lib/qlab/metrics.py
cat >/etc/systemd/system/qlab-edge-metrics.service <<'UNIT'
[Unit]
After=qlab-edge.service
Requires=qlab-edge.service
PartOf=qlab-edge.service
[Service]
User=haproxy
ExecStart=/usr/bin/python3 -I -B /usr/local/lib/qlab/metrics.py
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable wg-quick@qlab0 qlab-edge qlab-edge-metrics >&2
systemctl restart qlab-filter >&2
if systemctl is-active --quiet wg-quick@qlab0; then
  systemctl reload wg-quick@qlab0 >&2
else
  systemctl start wg-quick@qlab0 >&2
fi
systemctl restart qlab-edge >&2
systemctl restart qlab-edge-metrics >&2
systemctl is-active --quiet qlab-edge
wg show qlab0 public-key
