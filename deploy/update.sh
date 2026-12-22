#!/bin/sh
# Installs the newest GitHub release if it differs from the running binary, and
# goes back to the old one if the new one does not answer. Runs as root when the
# server's update tool asks for it, or by hand.
set -eu
url=https://github.com/thozoz/huawei-health-mcp/releases/latest/download
bin=/usr/local/bin/kalorihuawei
name=kalorihuawei-linux-amd64
state=/var/lib/kalorihuawei-update # only root writes here; the server reads "last"

rm -f /var/lib/kalorihuawei/update-request
mkdir -p "$state"
say() {
  echo "$(date '+%F %T.%N') $*" >"$state/last.new"
  mv "$state/last.new" "$state/last"
  echo "$*"
}
fail() { say "$*"; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
curl -fsSL --retry 2 -m 20 -O "$url/SHA256SUMS" || fail "could not reach GitHub, nothing was changed"
want=$(awk -v n="$name" '$2 == n {print $1}' SHA256SUMS)
[ -n "$want" ] || fail "the release has no checksum for $name, nothing was changed"
[ "$(sha256sum "$bin" | cut -d' ' -f1)" = "$want" ] && { say "already the newest release"; exit 0; }
[ "$(cat "$state/bad" 2>/dev/null)" = "$want" ] && fail "the newest release failed to start before, staying on the old one"

curl -fsSL --retry 2 -m 60 -O "$url/$name" || fail "download failed, nothing was changed"
sha256sum -c --ignore-missing --status SHA256SUMS || fail "checksum mismatch, nothing was changed"
answers() { # 401 means the server is up and asks for the key
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    sleep 2
    [ "$(curl -s -m 3 -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/mcp)" = 401 ] && return 0
  done
  return 1
}
say "installing a new release, the server restarts now"
sleep 1 # lets the update tool send that message
cp -p "$bin" "$bin.old"
install -m 755 "$name" "$bin.new" && mv "$bin.new" "$bin"
systemctl restart kalorihuawei || true # waits for the call that is running
if answers; then
  say "updated to $("$bin" -version)"
else
  echo "$want" >"$state/bad"
  mv "$bin.old" "$bin"
  systemctl restart kalorihuawei
  fail "the new release did not start, went back to the old one"
fi
