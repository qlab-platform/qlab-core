#!/bin/zsh
set -eu
setopt pipefail
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
vm=${QLAB_VM:-qlab-full}
gateway=${1:-auto}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
domain=$(multipass exec "$vm" -- sudo k3s kubectl -n qlab-git get ingress forgejo -o 'jsonpath={.spec.rules[0].host}')
domain=${domain#git.}
[[ "$domain" == *.* && "$domain" != *[^a-z0-9.-]* ]] || exit 1
multipass exec "$vm" -- sudo qlab gateway list > "$tmp/list"
while read -r name ip enabled platform visibility; do
  [[ "$gateway" == auto || "$gateway" == "$name" ]] || continue
  [[ "$enabled" == enabled=true && "$platform" == platform=true ]] || continue
  [[ "$ip" != *[^0-9.]* && "$name" != *[^a-z0-9-]* ]] || continue
  (
    latency=$(curl -fsS --noproxy '*' --resolve "git.$domain:443:$ip" --max-time 6 -o "$tmp/$name.json" -w '%{time_total}' "https://git.$domain/api/healthz") || exit 0
    grep -Eq '"status":[[:space:]]*"pass"' "$tmp/$name.json" || exit 0
    print "$latency $ip $name" > "$tmp/$name.ok"
  ) &
done < "$tmp/list"
wait
results=("$tmp"/*.ok(N))
if (( ! ${#results} )); then
  print -u2 "Нет доступных шлюзов QLab для $gateway"
  exit 1
fi
read -r elapsed ip name <<< "$(LC_ALL=C sort -n "$results[@]" | head -1)"
print "QLab · $name ($ip) · ${elapsed}s"
[[ "${2:-}" != --check ]] || exit 0
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --user-data-dir="$tmp/chrome" --no-first-run --no-default-browser-check \
  --host-resolver-rules="MAP git.$domain $ip, MAP auth.$domain $ip, MAP *.self.$domain $ip, MAP *.apps.$domain $ip" \
  "https://git.$domain/user/oauth2/authelia"
