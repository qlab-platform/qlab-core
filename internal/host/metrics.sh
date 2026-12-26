#!/bin/bash
set -euo pipefail
umask 077
file=$(mktemp /run/qlab-host.XXXXXX)
trap 'rm -f "$file"' EXIT
{
 echo "qlab_host_timestamp_seconds $(date +%s)"
 df -B1 --output=size,avail /var/lib/rancher/k3s | awk 'NR==2{print "qlab_host_disk_bytes",$1; print "qlab_host_available_bytes",$2}'
 awk '/^MemAvailable:/{printf "qlab_host_memory_available_bytes %.0f\n",$2*1024}' /proc/meminfo
 for f in /sys/class/thermal/thermal_zone*/temp /sys/class/hwmon/hwmon*/temp*_input; do
  [[ -r $f ]] && cat "$f" 2>/dev/null || :
 done | awk '/^[0-9]+$/ && $1>0 && $1<150000 && $1>m{m=$1} END{if(m)print "qlab_host_temperature_celsius",m/1000}'
 for b in /sys/class/power_supply/*; do
  [[ -r $b/capacity && $(cat "$b/type") == Battery ]] || continue
  cap=$(cat "$b/capacity")
  [[ $cap =~ ^[0-9]+$ ]] || continue
  discharging=0
  if grep -qx Discharging "$b/status"; then discharging=1; fi
  printf 'qlab_host_battery_percent{battery="%s"} %d\nqlab_host_discharging{battery="%s"} %d\n' "${b##*/}" "$cap" "${b##*/}" "$discharging"
 done
 if [[ -s /etc/qlab-backup/repository ]]; then
  ts=0
  read -r ts </var/lib/qlab/last-backup 2>/dev/null || ts=0
  [[ $ts =~ ^[0-9]+$ ]] && echo "qlab_host_backup_seconds $ts"
 fi
 for check in firewall audit; do
  ok=0
  case $check in
   firewall) nft list chain inet qlab_host inbound | grep -q 'counter .*drop' && ok=1 ;;
   audit) test -s /var/log/qlab/audit.log && ok=1 ;;
  esac
  echo "qlab_host_${check}_ok $ok"
 done
} >"$file"
k3s kubectl --request-timeout=8s -n qlab-self create configmap qlab-host --from-file=metrics="$file" --dry-run=client -o yaml |
 k3s kubectl --request-timeout=8s -n qlab-self apply -f -
