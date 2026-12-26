#!/bin/bash
# Single-node K3s (SQLite). This runs only with a configured restic repository.
set -euo pipefail
umask 077
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
export RESTIC_PASSWORD_FILE=/etc/qlab-backup/password
export RESTIC_REPOSITORY_FILE=/etc/qlab-backup/repository
test -s "$RESTIC_PASSWORD_FILE"
test -s "$RESTIC_REPOSITORY_FILE"
restic snapshots --latest 1 >/dev/null
tmp=$(mktemp -d /var/lib/qlab/backup.XXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
cd "$tmp"
python3 - <<'PY'
import sqlite3
src=sqlite3.connect('file:/var/lib/rancher/k3s/server/db/state.db?mode=ro',uri=True)
dst=sqlite3.connect('state.db')
src.backup(dst,pages=512)
if dst.execute('pragma quick_check').fetchone()!=('ok',):
    raise RuntimeError("SQLite backup failed")
dst.close()
src.close()
PY
k3s kubectl get clusters.postgresql.cnpg.io -A -o jsonpath='{range .items[*]}{.metadata.namespace}{" "}{.metadata.name}{" "}{.status.currentPrimary}{"\n"}{end}' >clusters
test -s clusters
while read -r ns cluster primary; do
 test -n "$primary"
 k3s kubectl exec -n "$ns" "$primary" -c postgres -- pg_dumpall -U postgres >"$ns.$cluster.sql"
 test -s "$ns.$cluster.sql"
done <clusters
# Keep the password and repository configuration outside the snapshot.
restic backup --tag qlab --exclude '/var/lib/rancher/k3s/server/db' . /etc/qlab /etc/rancher/k3s /var/lib/rancher/k3s/server /var/lib/rancher/k3s/storage
restic check
date +%s >/var/lib/qlab/last-backup
