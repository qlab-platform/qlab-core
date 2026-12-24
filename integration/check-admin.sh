#!/bin/sh
# Runs only on a disposable qlab.test guest. Never print credentials or OAuth URLs.
set -eu
umask 077
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
pw=/etc/qlab/administrator.password
test "$(stat -c '%a:%u' "$pw")" = 600:0
cp "$pw" "$dir/original"
./bootstrap install qlab.test
cmp -s "$dir/original" "$pw"
cd "$dir"
ip=$(cat /etc/qlab/gitops/traefik)
request() {
    curl -fsS --max-time 30 --cacert /etc/qlab/access-ca.crt \
        --resolve auth.qlab.test:443:$ip --resolve git.qlab.test:443:$ip \
        -b cookie -c cookie "$@"
}
post() {
    request -H 'Content-Type: application/json' -H 'Origin: https://auth.qlab.test' -d @- "$@"
}
python3 -c 'import json,sys; print(json.dumps(dict(username="administrator",password=sys.stdin.read().strip())))' < "$pw" |
    post https://auth.qlab.test/api/firstfactor | grep -q '"OK"'
request -L -w '%{url_effective}' https://git.qlab.test/user/oauth2/authelia -o /dev/null > consent
url="https://auth.qlab.test/api/oidc/consent?$(cut -d? -f2 consent)"
request "$url" -o /dev/null
python3 -c 'import json,urllib.parse as u; flow=u.parse_qs(u.urlsplit(open("consent").read()).query)["flow_id"][0]; print(json.dumps(dict(client_id="forgejo",consent=True,pre_configure=False,flow_id=flow)))' | post "$url" > reply
request -L "$(python3 -c 'import json;print(json.load(open("reply"))["data"]["redirect_uri"])')" -o /dev/null
k3s kubectl -n qlab-git exec deploy/forgejo -c forgejo -- forgejo admin user list |
    awk '$2=="administrator" && $4=="true" && $5=="true" {n++} END {exit n!=1}'
