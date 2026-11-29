#!/usr/bin/env bash
# Verify a running gantry box against its own host.toml. Read-only.
# Run after every install, switch or upgrade, as root:
#   ssh dsouza-lab sudo bash -s < scripts/verify-host.sh
# Prints one line per check and exits non-zero if any check fails.
# Grows with each milestone; see docs/spec.md for the full list.
set -uo pipefail

cfg=/usr/share/gantry/host.toml
fail=0
ok()   { echo "ok   $*"; }
bad()  { echo "FAIL $*"; fail=1; }
check() { local d=$1; shift; if "$@" >/dev/null 2>&1; then ok "$d"; else bad "$d"; fi; }
# sshd -T prints keywords in CamelCase on current OpenSSH, so its checks are
# case-insensitive.
# Value of a top-level or [section] key from the rendered host.toml.
get() { awk -v sec="$1" -v key="$2" '
  /^\[/ { cur = $0; gsub(/[][ ]/, "", cur); next }
  cur == sec && $1 == key { sub(/^[^=]*= */, ""); gsub(/^"|"$/, ""); print; exit }' "$cfg"; }

[ "$(id -u)" = 0 ] || { echo "run as root (sudo)"; exit 2; }
[ -r "$cfg" ] || { bad "$cfg missing: not a gantry image"; exit 1; }

echo "== image"
. /usr/lib/os-release
check "IMAGE_ID=gantry ($PRETTY_NAME)" test "${IMAGE_ID:-}" = gantry
booted=$(bootc status --format=json 2>/dev/null \
  | jq -r '.status.booted.image.image | "\(.transport):\(.image)"' 2>/dev/null)
if [ -n "$booted" ]; then ok "booted via bootc: $booted"; else bad "bootc status: no booted image"; fi
check "/usr is read-only" bash -c '! touch /usr/.gantry-rw-test 2>/dev/null'

echo "== identity"
check "hostname is $(get '' hostname)" test "$(hostname)" = "$(get '' hostname)"
check "timezone is $(get '' timezone)" test "$(timedatectl show -p Timezone --value)" = "$(get '' timezone)"

echo "== admin and ssh"
u=$(get admin user)
check "admin user $u exists (uid 1000)" test "$(id -u "$u" 2>/dev/null)" = 1000
check "admin home owned by $u" test "$(stat -c %U "/var/home/$u" 2>/dev/null)" = "$u"
check "keys file in the image" test -s "/usr/share/gantry/ssh/$u.keys"
eff=$(sshd -T -C "user=$u,host=verify,addr=203.0.113.9" 2>/dev/null)
for kv in "passwordauthentication no" "kbdinteractiveauthentication no" "permitrootlogin no" \
          "authenticationmethods publickey" "allowusers $u" "authorizedkeysfile /usr/share/gantry/ssh/%u.keys"; do
  check "sshd: $kv" grep -qix "$kv" <<< "$eff"
done
check "sshd running" systemctl is-active --quiet sshd

echo "== network"
# Only 22, 80 and 443 may listen on a non-loopback address.
extra=$(ss -Hltnu | awk '{print $5}' | grep -Ev '^(127\.|\[::1\]|\[::ffff:127\.)' \
  | sed -E 's/.*:([0-9]+)$/\1/' | sort -un | grep -Evx '22|80|443' | tr '\n' ' ')
if [ -z "$extra" ]; then ok "non-loopback listeners only on 22/80/443"; else bad "unexpected non-loopback listeners on: $extra"; fi

echo "== secrets"
# Every *_file in host.toml must exist, root-owned, mode 0600.
while read -r key path; do
  if [ ! -e "$path" ]; then bad "$key: $path missing"
  elif [ "$(stat -c '%U:%G %a' "$path")" != "root:root 600" ]; then
    bad "$key: $path is $(stat -c '%U:%G %a' "$path"), want root:root 600"
  else ok "$key: $path"; fi
done < <(sed -nE 's/^[[:space:]]*([a-z_]+_file) = "(\/.*)"$/\1 \2/p' "$cfg")

echo "== units"
failed=$(systemctl --failed --no-legend --plain | awk '{print $1}' | tr '\n' ' ')
if [ -z "$failed" ]; then ok "no failed units"; else bad "failed units: $failed"; fi

echo
if [ "$fail" -eq 0 ]; then echo "verify-host: all checks passed"; else echo "verify-host: FAILURES above"; fi
exit "$fail"
