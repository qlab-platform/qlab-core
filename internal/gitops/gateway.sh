#!/bin/bash
set -euo pipefail
umask 077
[[ -s /root/.ssh/authorized_keys && -n ${SSH_CONNECTION:-} ]]
ssh_port=${SSH_CONNECTION##* }
[[ $ssh_port =~ ^[0-9]+$ && $2 =~ ^[a-zA-Z0-9_-]{16,64}$ ]]
[[ $3 =~ ^[a-z0-9.-]+$ && $4 =~ ^(true|false)$ ]]
unit="qlab-guard-$2"
sshd -t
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
if ! (command -v wg-quick && command -v haproxy && command -v nft && command -v python3 && command -v curl && command -v unattended-upgrade) >/dev/null; then
  apt-get update -qq >&2
  apt-get install -y --no-install-recommends wireguard-tools haproxy nftables python3 curl unattended-upgrades >&2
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
mkdir -p previous
dropin=/etc/ssh/sshd_config.d/00-qlab-gateway.conf
if [[ -f $dropin ]]; then cp "$dropin" previous/ssh; else : >previous/ssh; fi
if [[ -s filter.nft ]]; then
 cp filter.nft previous/boot
 cp filter.nft previous/rules
else
 echo 'delete table inet qlab_edge' >previous/rules
 printf 'add table inet qlab_edge\ndelete table inet qlab_edge\n' >previous/boot
fi
cat >rollback.sh <<'ROLL'
#!/bin/bash
set -eu
cd /etc/qlab-gateway
cp previous/boot filter.nft
cp previous/ssh /etc/ssh/sshd_config.d/00-qlab-gateway.conf
systemctl reload ssh
nft -f previous/rules
ROLL
cat >confirm.sh <<'CONFIRM'
#!/bin/bash
set -eu
cd /etc/qlab-gateway
[[ $1 =~ ^[a-zA-Z0-9_-]{16,64}$ ]]
systemctl is-active --quiet "qlab-guard-$1.timer"
systemctl is-active --quiet qlab-edge
systemctl is-active --quiet qlab-edge-metrics
sshd -T | grep -Fx 'passwordauthentication no' >/dev/null
sshd -T | grep -Fx 'permitrootlogin prohibit-password' >/dev/null || sshd -T | grep -Fx 'permitrootlogin without-password' >/dev/null
nft list chain inet qlab_edge in | grep 'policy drop' >/dev/null
cp filter.nft previous/installed
systemctl stop "qlab-guard-$1.timer"
CONFIRM
cat >filter.next <<'NFT'
add table inet qlab_edge
delete table inet qlab_edge
table inet qlab_edge {
 chain in {
  type filter hook input priority -10; policy drop;
  iifname "lo" accept
  iifname != "qlab0" ip daddr 10.77.0.2 drop
  iifname "qlab0" ct state established,related accept
  iifname "qlab0" ip saddr 10.77.0.1 tcp dport { 9443, 9100 } accept
  iifname "qlab0" drop
  ct state invalid drop
  ct state established,related accept
  meta l4proto { icmp, ipv6-icmp } accept
  udp sport 67 udp dport 68 accept
  udp sport 547 udp dport 546 accept
  udp dport 51820 accept
  tcp dport { 80, 443 } accept
  tcp dport SSHPORT ct state new meter ssh4 { ip saddr timeout 2m limit rate over 20/minute burst 20 packets } counter drop
  tcp dport SSHPORT ct state new meter ssh6 { ip6 saddr timeout 2m limit rate over 20/minute burst 20 packets } counter drop
  tcp dport SSHPORT accept
  # ZABBIX
  counter drop
 }
 chain forward {
  type filter hook forward priority -10; policy drop;
  iifname "qlab0" drop
  oifname "qlab0" drop
 }
}
NFT
sed -i "s/SSHPORT/$ssh_port/g" filter.next
python3 - <<'ZBX'
import ipaddress,pathlib
p=pathlib.Path("filter.next")
allow=set()
for f in ["zabbix_agentd.conf","zabbix_agent2.conf"]:
    z=pathlib.Path("/etc/zabbix")/f
    if not z.exists(): continue
    for line in z.read_text().splitlines():
        if line.startswith("Server="):
            for source in line.split("=",1)[1].split(","):
                try: ip=ipaddress.ip_address(source.strip())
                except ValueError: continue
                if ip.version==4 and not ip.is_loopback: allow.add(str(ip))
if allow:
    p.write_text(p.read_text().replace("# ZABBIX","ip saddr { "+", ".join(sorted(allow))+" } tcp dport 10050 accept"))
ZBX
nft -c -f filter.next
systemd-run --quiet --on-active=180s --unit="$unit" /bin/bash /etc/qlab-gateway/rollback.sh
mv filter.next filter.nft
cat >"$dropin" <<'SSH'
PermitRootLogin prohibit-password
PubkeyAuthentication yes
AuthenticationMethods publickey
PasswordAuthentication no
KbdInteractiveAuthentication no
DisableForwarding yes
AllowTcpForwarding no
AllowAgentForwarding no
X11Forwarding no
PermitTunnel no
MaxAuthTries 3
LoginGraceTime 30
MaxStartups 10:30:50
SSH
sshd -t
systemctl reload ssh
cat >/etc/apt/apt.conf.d/52qlab-edge <<'UPDATES'
APT::Periodic::Enable "1";
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
Unattended-Upgrade::Automatic-Reboot "false";
UPDATES
systemctl enable --now apt-daily.timer apt-daily-upgrade.timer >&2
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
  maxconnrate 800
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
  stick-table type ip size 100k expire 1m store conn_cur,conn_rate(10s)
  tcp-request connection track-sc0 src
  tcp-request connection reject if { sc0_conn_cur gt 150 } || { sc0_conn_rate gt 300 }
  server cluster 10.77.0.1:80 send-proxy-v2
listen https
  bind 0.0.0.0:443
  stick-table type ip size 100k expire 1m store conn_cur,conn_rate(10s)
  tcp-request connection track-sc0 src
  tcp-request connection reject if { sc0_conn_cur gt 150 } || { sc0_conn_rate gt 300 }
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
        for name in ("ssh_failed","ssh_accepted","firewall_drops","https_up"):
            try: data[name]=int(open("/run/qlab-audit/"+name).read())
            except (ValueError,OSError): pass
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
if [[ $4 == true ]]; then echo "git.$3" >probe; else : >probe; fi
cat >/usr/local/lib/qlab/audit.sh <<'AUDIT'
#!/bin/bash
set -eu
install -d -m755 /run/qlab-audit
cd /run/qlab-audit
journalctl -u ssh --since '5 minutes ago' -n 10000 -o cat --no-pager | awk '
/Failed (password|publickey)|Invalid user/ {fail++}
/Accepted publickey/ {ok++}
END {print fail+0 > "ssh_failed";print ok+0 > "ssh_accepted"}'
nft list chain inet qlab_edge in | awk '/counter packets/ {total+=$3}END{print total+0}' >firewall_drops
chmod 644 ssh_failed ssh_accepted firewall_drops

if [[ -s /etc/qlab-gateway/probe ]]; then
  host=$(cat /etc/qlab-gateway/probe)
  if curl -fsS --noproxy '*' --resolve "$host:443:127.0.0.1" --max-time 8 "https://$host/api/healthz" | grep -Eq '"status":[[:space:]]*"pass"'; then
    echo 1 >https_up
  else
    echo 0 >https_up
  fi
  chmod 644 https_up
fi
AUDIT
cat >/etc/systemd/system/qlab-audit.timer <<'TIMER'
[Timer]
OnBootSec=10
OnUnitActiveSec=30
AccuracySec=5
[Install]
WantedBy=timers.target
TIMER
cat >/etc/systemd/system/qlab-audit.service <<'UNIT'
[Service]
Type=oneshot
ExecStart=/bin/bash /usr/local/lib/qlab/audit.sh
ProtectHome=true
PrivateTmp=true
NoNewPrivileges=true
UNIT
# Independent of Kubernetes and its Telegram Secret. Only the local VPS
# needs this optional second bot. Preserve credentials and state on upgrade.
cat >/usr/local/lib/qlab/watch.py <<'WATCH'
import getpass, json, os, re, socket, subprocess, sys, time
from pathlib import Path
from urllib.parse import urlencode
from urllib.request import urlopen

root = Path('/etc/qlab-gateway')
credentials = root/'watch.json'
state = Path('/var/lib/qlab-watch/state.json')


def save(path, data):
    tmp = path.with_suffix('.tmp')
    tmp.write_text(json.dumps(data))
    tmp.replace(path)


def send(cfg, text):
    body = urlencode({'chat_id':cfg['chat'], 'text':text}).encode()
    url = 'https://api.telegram.org/bot'+cfg['token']+'/sendMessage'
    with urlopen(url, body, timeout=10) as response:
        if not json.load(response)['ok']:
            raise ValueError()


def configure():
    if os.getuid() or not sys.stdin.isatty():
        sys.exit('Run as root in a terminal')
    token = getpass.getpass('Dedicated gateway Telegram token: ').strip()
    chat = getpass.getpass('Telegram chat ID: ').strip()
    if not re.fullmatch(r'[0-9]+:[a-zA-Z0-9_-]+',token) or not re.fullmatch(r'-?[0-9]+',chat):
        sys.exit('Invalid token or chat ID')
    save(credentials, dict(token=token,chat=chat))
    print('Saved. Alerts start automatically.')


def probe():
    if subprocess.run(['systemctl','is-active','--quiet','qlab-edge.service']).returncode:
        return 'HAProxy inactive'
    try:
        with socket.create_connection(('10.77.0.1',443),timeout=6):
            pass
    except OSError:
        return 'Tunnel or cluster unreachable'
    host = (root/'probe').read_text().strip()
    if host:
        try:
            raw = subprocess.check_output(['curl','-fsS','--noproxy','*','--max-time','8',
                    '--resolve',host+':443:127.0.0.1','https://'+host+'/api/healthz'],
                    stderr=subprocess.DEVNULL,timeout=10)
            if json.loads(raw)['status']=='pass':
                return ''
        except (ValueError,KeyError,TypeError,subprocess.SubprocessError):
            pass
        return 'Forgejo HTTPS failed'
    return ''


def transition(previous, reason, now, report):
    if not reason:
        if previous.get('sent'):
            report('🟢 QLab reachable again')
        return {}
    since = min(now,previous.get('since',now))
    if not previous.get('sent') and now-since >= 180:
        report('🔴 QLab unavailable for '+str((now-since)//60)+' min · '+reason)
        return dict(since=since,sent=True)
    return dict(since=since,sent=previous.get('sent',False))


def main():
    os.umask(0o077)
    if sys.argv[1:]==['configure']:
        configure()
        return
    reason = probe()
    print(reason or 'QLab reachable')
    previous = json.loads(state.read_text()) if state.exists() else {}
    if not credentials.exists():
        return
    cfg = json.loads(credentials.read_text())
    current = transition(previous,reason,int(time.time()),
                         lambda msg:send(cfg,msg+' · '+socket.gethostname()))
    if current!=previous:
        save(state,current)


if __name__=='__main__':
    try:
        main()
    except Exception as exc:
        sys.exit('QLab gateway check failed: '+type(exc).__name__)
WATCH
cat >/usr/local/sbin/qlab-watch-telegram <<'COMMAND'
#!/bin/sh
exec /usr/bin/python3 -I -B /usr/local/lib/qlab/watch.py configure
COMMAND
chmod 700 /usr/local/sbin/qlab-watch-telegram
cat >/etc/systemd/system/qlab-watch.service <<'UNIT'
[Unit]
After=network-online.target wg-quick@qlab0.service
[Service]
Type=oneshot
ExecStart=/usr/bin/python3 -I -B /usr/local/lib/qlab/watch.py
StateDirectory=qlab-watch
StateDirectoryMode=0700
TimeoutStartSec=35
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
NoNewPrivileges=true
UNIT
cat >/etc/systemd/system/qlab-watch.timer <<'UNIT'
[Timer]
OnBootSec=30
OnUnitInactiveSec=30
AccuracySec=2
[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemctl enable --now qlab-watch.timer qlab-audit.timer >&2
systemctl enable wg-quick@qlab0 qlab-edge qlab-edge-metrics >&2
if systemctl is-active --quiet qlab-filter; then nft -f filter.nft; else systemctl start qlab-filter >&2; fi
if systemctl is-active --quiet wg-quick@qlab0; then
  [[ $(wg show qlab0 peers) == "$1" ]] || exit 1
else
  systemctl start wg-quick@qlab0 >&2
fi
systemctl restart qlab-edge >&2
systemctl restart qlab-edge-metrics >&2
systemctl is-active --quiet qlab-edge
wg show qlab0 public-key
