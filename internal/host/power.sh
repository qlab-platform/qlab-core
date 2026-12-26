#!/bin/bash
set -euo pipefail

configure_shutdown() {
 local folder=/var/lib/rancher/k3s/agent/etc/kubelet.conf.d
 local logind=/etc/systemd/logind.conf.d
 install -d -m755 "$folder" "$logind"
 local drop="$folder/90-qlab-shutdown.conf"
 if [[ -f $drop && ! -f $dir/shutdown-managed ]]; then
  echo "Review unmanaged $drop" >&2
  return 1
 fi
 if ! cmp -s shutdown.yaml "$drop"; then
  if [[ -f /etc/systemd/system/k3s.service ]]; then
   grep -q '^Description=QLab K3s server$' /etc/systemd/system/k3s.service
   [[ $(k get nodes -o name | wc -l) == 1 ]]
   touch "$dir/shutdown-restart"
  fi
  touch "$dir/shutdown-managed"
  install -m600 shutdown.yaml "$drop"
 fi
 # Sort after Ubuntu's unattended-upgrades-logind-maxdelay.conf.
 printf '[Login]\nInhibitDelayMaxSec=130s\n' >"$logind/zz-qlab-shutdown.conf"
 chmod 644 "$logind/zz-qlab-shutdown.conf"
 if systemctl is-active --quiet systemd-logind; then
  systemctl kill --kill-whom=main --signal=HUP systemd-logind
 fi
}

install_node_checks() {
 install -m700 node.py "$dir/node.py"
 if [[ ! -e /etc/qlab/power.json ]]; then
  printf '%s\n' '{"shutdownOnLowBattery":true,"shutdownThreshold":10,"shutdownDelay":60}' >/etc/qlab/power.json
 fi
 local task interval first condition
 for task in power boot; do
  interval=10; first=10; condition=''
  if [[ $task == boot ]]; then
   interval=30; first=30; condition='ConditionPathExists=!/run/qlab-node/complete'
  fi
  cat >"/etc/systemd/system/qlab-$task.service" <<UNIT
[Unit]
Description=QLab $task check
$condition
[Service]
Type=oneshot
RuntimeDirectory=qlab-node
RuntimeDirectoryMode=0700
RuntimeDirectoryPreserve=yes
ExecStart=/usr/bin/python3 -I -B $dir/node.py $task
TimeoutStartSec=90
UMask=0077
NoNewPrivileges=yes
PrivateTmp=yes
UNIT
  cat >"/etc/systemd/system/qlab-$task.timer" <<UNIT
[Timer]
OnBootSec=$first
OnUnitActiveSec=$interval
AccuracySec=1
[Install]
WantedBy=timers.target
UNIT
 done
}

shutdown_ok() {
 local name
 name=$(k get node -o jsonpath='{.items[0].metadata.name}') || return 1
 k get --raw "/api/v1/nodes/$name/proxy/configz" | python3 -c '
import sys,json
v=json.load(sys.stdin)["kubeletconfig"]
sys.exit(not (v.get("shutdownGracePeriod") in ("2m0s","120s") and v.get("shutdownGracePeriodCriticalPods")=="30s"))' || return 1
 busctl get-property org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager InhibitDelayMaxUSec | awk '$2>=120000000{ok=1} END{exit !ok}' || return 1
 systemd-inhibit --list --no-pager | grep -Ei 'kubelet.*shutdown|k3s.*shutdown'
}
