#!/bin/bash
set -euo pipefail
umask 077
source ./power.sh
dir=/etc/qlab/security
config=/etc/rancher/k3s/config.yaml.d/90-qlab.yaml
k() { k3s kubectl --request-timeout=12s "$@"; }
report() {
 local name=$1
 shift
 if "$@" >/dev/null 2>&1; then echo "[ok] $name"; else echo "[!] $name"; failed=1; fi
}
encrypted() { k3s secrets-encrypt status | grep 'Encryption Status: Enabled' >/dev/null; }
ssh_safe() {
 local s
 s=$(sshd -T) && grep -qx 'passwordauthentication no' <<<"$s" &&
 grep -qx 'kbdinteractiveauthentication no' <<<"$s" &&
 grep -Eq '^permitrootlogin (no|without-password|prohibit-password)$' <<<"$s"
}
restricted() { [[ $(k get ns "$1" -o 'jsonpath={.metadata.labels.pod-security\.kubernetes\.io/enforce}') == restricted ]]; }
fresh() { local ts; ts=$(k -n qlab-self get cm qlab-host -o jsonpath='{.data.metrics}' | awk '/^qlab_host_timestamp_seconds /{print $2}'); [[ $ts =~ ^[0-9]+$ && $(( $(date +%s) - ts )) -lt 240 ]]; }
recent_backup() {
 local ts
 read -r ts </var/lib/qlab/last-backup || return 1
 [[ $ts =~ ^[0-9]+$ && $(( $(date +%s) - ts )) -lt 129600 ]]
}
kernel_ok() {
 [[ $(sysctl -n fs.protected_hardlinks fs.protected_symlinks kernel.dmesg_restrict kernel.kptr_restrict | xargs) == '1 1 1 2' ]]
}
status() {
 failed=0
 report 'Firewall' bash -o pipefail -c 'nft list chain inet qlab_host inbound | grep -q "counter .*drop"'
 report 'SSH password and interactive login disabled' ssh_safe
 report 'Automatic updates' systemctl is-active apt-daily-upgrade.timer
 report 'Update policy' grep -Fx 'APT::Periodic::Unattended-Upgrade "1";' /etc/apt/apt.conf.d/99qlab
 report 'Kernel protection' kernel_ok
 report 'Secrets encryption' encrypted
 report 'Graceful shutdown' shutdown_ok
 report 'Power timer' systemctl is-active qlab-power.timer
 report 'Boot timer' systemctl is-active qlab-boot.timer
 report 'Audit log' test -s /var/log/qlab/audit.log
 report 'Kubelet PID limit' bash -o pipefail -c 'k3s kubectl get --raw "/api/v1/nodes/$(k3s kubectl get nodes -o jsonpath="{.items[0].metadata.name}")/proxy/configz" | grep -Eq "\"pod(Pids|PID)Limit\":[[:space:]]*512"'
 report 'Cilium' k -n kube-system rollout status ds/cilium --timeout=8s
 for ns in qlab-auth qlab-git qlab-system qlab-infra; do
  report "$ns ingress" k -n "$ns" get networkpolicy qlab-system-ingress
 done
 local namespaces
 namespaces=$(k get ns -o jsonpath='{.items[*].metadata.name}') || return 1
 for ns in $namespaces; do
  [[ $ns == tenant-* ]] || continue
  report "$ns restricted" restricted "$ns"
  report "$ns isolation" k -n "$ns" get networkpolicy/apps ciliumnetworkpolicy/apps-dns
  report "$ns quotas" k -n "$ns" get resourcequota/compute resourcequota/sandbox limitrange/container-defaults
 done
 report 'Host monitoring' systemctl is-active qlab-host.timer
 report 'Host metrics' fresh
 if k -n qlab-self get secret qlab-telegram -o name >/dev/null 2>&1; then
  echo '[ok] Telegram secret present'
 else echo '[optional] Telegram not configured'; fi
 if [[ -s /etc/qlab-backup/repository ]]; then
  report 'Backup timer' systemctl is-active qlab-backup.timer
  report 'Verified backup within 36 hours' recent_backup
 else echo '[optional] Backups not configured'; fi
 return "$failed"
}
if [[ $1 == overview ]]; then exec python3 -I -B node.py status; fi
if [[ $1 == status ]]; then status; exit; fi
if [[ $1 == monitor ]]; then
 install_node_checks
 install -m 700 backup.sh "$dir/backup.sh"
 install -d -m 700 /etc/qlab-backup
 cat >/etc/systemd/system/qlab-backup.service <<UNIT
[Unit]
After=k3s.service network-online.target
ConditionPathExists=/etc/qlab-backup/repository
[Service]
Type=oneshot
ExecStart=/bin/bash $dir/backup.sh
Nice=15
TimeoutStartSec=6h
UNIT
 cat >/etc/systemd/system/qlab-backup.timer <<UNIT
[Timer]
OnCalendar=*-*-* 03:15:00
Persistent=true
[Install]
WantedBy=timers.target
UNIT
 install -m 700 metrics.sh "$dir/metrics.sh"
 cat >/etc/systemd/system/qlab-host.service <<UNIT
[Unit]
After=k3s.service
[Service]
Type=oneshot
ExecStart=/bin/bash $dir/metrics.sh
TimeoutStartSec=40s
UNIT
 cat >/etc/systemd/system/qlab-host.timer <<UNIT
[Timer]
OnBootSec=90
OnUnitActiveSec=60
AccuracySec=5
[Install]
WantedBy=timers.target
UNIT
 systemctl daemon-reload
 systemctl enable --now qlab-host.timer qlab-backup.timer qlab-boot.timer qlab-power.timer
 systemctl start qlab-host.service
 exit
fi
[[ $1 == prepare || $1 == apply ]] || exit 2
if [[ -f /etc/systemd/system/k3s.service ]] && ! cmp -s k3s.yaml "$config"; then
 if [[ $1 != apply ]]; then echo 'Existing node: create a backup, then run security apply before install' >&2; exit 1; fi
 grep -q '^Description=QLab K3s server$' /etc/systemd/system/k3s.service
 [[ $(k get nodes -o name | wc -l) == 1 ]]
fi
for dropin in /etc/rancher/k3s/config.yaml.d/*.yaml; do
 if [[ -e $dropin && $dropin != "$config" ]]; then echo "Review $dropin before installing" >&2; exit 1; fi
done
if [[ -f /etc/rancher/k3s/config.yaml || ( -e $config && ! -f $dir/managed ) ]]; then
 echo 'Review existing K3s configuration before applying' >&2; exit 1
fi
if systemctl is-active --quiet ssh.socket && systemctl show -p Listen --value ssh.socket | grep -Eq ':[0-9]+ ' && systemctl show -p Listen --value ssh.socket | grep -Eo ':[0-9]+ ' | grep -vq '^:22 '; then
 echo "Custom SSH socket: review firewall first" >&2
 exit 1
fi
if ! command -v nft >/dev/null || ! dpkg-query -W -f='${Status}' unattended-upgrades 2>/dev/null | grep -q 'install ok installed'; then
 apt-get update
 apt-get install -y --no-install-recommends nftables unattended-upgrades
fi
if command -v sshd >/dev/null; then
 sshd -T | awk '$1=="port" && $2!=22{exit 1}' || { echo 'Custom SSH port: review firewall first'; exit 1; }
 if ! ssh_safe; then echo 'SSH password login enabled. Verify key access and disable password login before install.' >&2; exit 1; fi
fi
install -d -m 700 "$dir" "$(dirname "$config")"
install -d -m 750 /var/log/qlab
nft -c -f firewall.nft
install -m 600 firewall.nft "$dir/firewall.nft"
cat >/etc/systemd/system/qlab-firewall.service <<UNIT
[Unit]
DefaultDependencies=no
After=local-fs.target nftables.service
Before=network-pre.target k3s.service shutdown.target
Wants=network-pre.target
Conflicts=shutdown.target
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/sbin/nft -f $dir/firewall.nft
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable qlab-firewall.service
systemctl restart qlab-firewall.service
cat >/etc/apt/apt.conf.d/99qlab <<'APT'
APT::Periodic::Enable "1";
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
Unattended-Upgrade::Automatic-Reboot "false";
APT
systemctl enable --now apt-daily.timer apt-daily-upgrade.timer
cat >/etc/sysctl.d/90-qlab.conf <<'SYS'
fs.protected_hardlinks=1
fs.protected_symlinks=1
kernel.dmesg_restrict=1
kernel.kptr_restrict=2
SYS
sysctl -p /etc/sysctl.d/90-qlab.conf
if [[ -d /sys/class/power_supply ]] && compgen -G '/sys/class/power_supply/*/capacity' >/dev/null; then
 install -d /etc/systemd/logind.conf.d
 printf '[Login]\nHandleLidSwitch=ignore\nHandleLidSwitchExternalPower=ignore\nHandleLidSwitchDocked=ignore\n' >/etc/systemd/logind.conf.d/90-qlab.conf
fi
configure_shutdown
install -m 600 audit.yaml "$dir/audit.yaml"
touch "$dir/managed"
if ! cmp -s k3s.yaml "$config"; then
 if [[ -f /etc/systemd/system/k3s.service ]]; then touch "$dir/migrating"; fi
 install -m 600 k3s.yaml "$config"
fi
if [[ -f $dir/migrating || -f $dir/shutdown-restart ]]; then
 if [[ -f $dir/migrating && $1 != apply ]]; then exit 1; fi
 systemctl restart k3s
 # readyz may succeed before the node encryption annotations and the
 # kubelet inhibitor are available. Keep the restart marker until all pass.
 ready=false
 for i in {1..60}; do
  if k get --raw=/readyz >/dev/null 2>&1 && encrypted >/dev/null 2>&1 && shutdown_ok >/dev/null 2>&1; then
   ready=true
   break
  fi
  sleep 2
 done
 if [[ $ready != true ]]; then echo "K3s readiness, encryption or graceful shutdown check failed" >&2; exit 1; fi
 if [[ -f $dir/shutdown-restart ]]; then rm "$dir/shutdown-restart"; fi
fi
if [[ -f $dir/migrating ]]; then
 if ! k3s kubectl get secrets -A -o json | k3s kubectl replace -f - >/dev/null 2>/dev/null; then
  echo "Secret rewrite incomplete. Retry security apply." >&2; exit 1
 fi
 rm "$dir/migrating"
fi
