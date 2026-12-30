#!/bin/sh
# Keep credential hashes inside the disposable guest.
set -eu
umask 077
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT

snapshot() {
    sha256sum /etc/qlab/administrator.password /etc/qlab/gitops/grafana-key /etc/qlab/gitops/age-acme
    for pvc in grafana prom-qlab qlab-logs; do
        record=$(k3s kubectl -n qlab-self get pvc "$pvc" -o jsonpath='{.metadata.uid}:{.spec.volumeName}:{.status.phase}')
        case "$record" in
            ?*:?*:Bound) printf '%s\n' "$record" ;;
            *) echo "PVC $pvc is not bound" >&2; exit 1 ;;
        esac
    done
}

snapshot >"$dir/before"
./previous update ./bootstrap
cmp -s ./bootstrap /usr/local/bin/qlab || { echo "unexpected installed binary" >&2; exit 1; }
snapshot >"$dir/after"
cmp -s "$dir/before" "$dir/after" || { echo "upgrade changed credentials or persistent volumes" >&2; exit 1; }
