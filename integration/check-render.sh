#!/bin/sh
# Run only on a fresh disposable guest, before installation.
set -eu
umask 077
dir=$(mktemp -d)
old=$PWD/previous
new=$PWD/bootstrap
mkdir /seed
trap 'rm -rf "$dir"; rm -f /seed/domain; rmdir /seed' EXIT
printf qlab.test >/seed/domain
"$old" plan --config qlab.yaml >"$dir/old.plan"
"$new" plan --config qlab.yaml >"$dir/new.plan"
cmp "$dir/old.plan" "$dir/new.plan"
cd "$dir"
mkdir apps envs secrets routes
export ARGOCD_APP_NAME=qlab-deployments-acme
compare() {
    "$old" generate-gitops >before
    "$new" generate-gitops >after
    test -s before
    cmp before after
}
cat >apps/shop.yaml <<'YAML'
image: example.com/shop:1
port: 8080
replicas: 2
YAML
compare
cat >>apps/shop.yaml <<'YAML'
metrics: {port: 9091}
health: {}
ready: {}
startup: {}
resources:
  limits: {cpu: 100m, memory: 128Mi}
YAML
printf '%s\n' "FEATURE: 'true'" "EMPTY: ''" 'TEXT: $(SECRET)' >envs/shop.yaml
printf 'opaque fixture' >secrets/shop.yaml
compare
echo 'unknown: true' >>apps/shop.yaml
for binary in "$old" "$new"; do
    if "$binary" generate-gitops >out 2>err; then
        echo 'unknown field was accepted' >&2
        exit 1
    fi
    test -s err
done
export ARGOCD_APP_NAME=qlab-publications-acme
printf '%s\n' 'application: shop' 'visibility: private' >routes/shop.yaml
compare
echo 'Plan, deployments, validation and private publication verified'
