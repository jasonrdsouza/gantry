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
warn() { echo "warn $*"; }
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
# Local builds are for testing only (D38): warn while booted from one, and
# once back on the registry, fail on anything the test left behind.
if [[ "$booted" == registry:* ]]; then
  # The box enforces signatures once switched with --enforce-container-sigpolicy (D40).
  sig=$(bootc status --format=json 2>/dev/null | jq -r '.spec.image.signature // "none"')
  if [ "$sig" = containerPolicy ]; then ok "signature enforcement on (containerPolicy)"
  else bad "signature enforcement off (signature: $sig); switch with --enforce-container-sigpolicy"; fi
  check "policy default rejects" jq -e '.default == [{"type": "reject"}]' /usr/share/containers/policy.json
  check "no /etc policy overrides /usr" test ! -e /etc/containers/policy.json
  check "no leftover local gantry images" bash -c '[ -z "$(podman images -q localhost/gantry 2>/dev/null)" ]'
  check "no leftover /var/tmp/gantry-src" test ! -e /var/tmp/gantry-src
else
  warn "booted from a local build; switch back to $(get updates image) when testing is done"
fi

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

echo "== firewall"
check "firewalld active" systemctl is-active --quiet firewalld
dz=$(firewall-cmd --get-default-zone 2>/dev/null)
check "default zone $dz targets DROP" test "$(firewall-cmd --permanent --zone="$dz" --get-target 2>/dev/null)" = DROP
check "no local zone overrides in /etc" bash -c '! ls /etc/firewalld/zones/*.xml >/dev/null 2>&1'
check "ssh not open to all" bash -c "! firewall-cmd --zone='$dz' --list-services | grep -qw ssh"
rules=$(firewall-cmd --zone="$dz" --list-rich-rules)
while read -r src; do
  [ -n "$src" ] && check "ssh allowed from $src" grep -q "source address=\"$src\" service name=\"ssh\" accept" <<< "$rules"
done < <(sed -n 's/^ *ssh_from = \[\(.*\)\]/\1/p' "$cfg" | tr -d '" ' | tr ',' '\n')

echo "== web and logs"
check "caddy active" systemctl is-active --quiet caddy
check "caddy runs gantry's Caddyfile" bash -c 'systemctl show caddy -p ExecStart --value | grep -q /usr/share/gantry/Caddyfile'
domain=$(sed -n 's/^[[:space:]]*domain = "\([^"]*\)".*/\1/p' "$cfg")
check "ping.$domain answers pong over TLS (D52)" bash -c '[ "$(curl -fsS --max-time 10 --resolve "ping.$0:443:127.0.0.1" "https://ping.$0/")" = pong ]' "$domain"
check "journal is persistent" test -d /var/log/journal
# A secret must never reach the journal (alerts quote it, backups keep it).
# Count matches only; never print them.
check "no secret values in this boot's journal" \
  bash -c '[ "$(journalctl -b -o cat | grep -cE "^[A-Z_]*(HASH|TOKEN|SECRET|PASSWORD)=")" = 0 ]'
check "mDNS/LLMNR off" bash -c '[ "$(resolvectl mdns 2>/dev/null | grep -c yes)" = 0 ] && [ "$(resolvectl llmnr 2>/dev/null | grep -c yes)" = 0 ]'

echo "== secrets"
# Every *_file in host.toml must exist, root-owned, mode 0600.
while read -r key path; do
  if [ ! -e "$path" ]; then bad "$key: $path missing"
  elif [ "$(stat -c '%U:%G %a' "$path")" != "root:root 600" ]; then
    bad "$key: $path is $(stat -c '%U:%G %a' "$path"), want root:root 600"
  else ok "$key: $path"; fi
done < <(sed -nE 's/^[[:space:]]*([a-z_]+_file) = "(\/.*)"$/\1 \2/p' "$cfg")

echo "== alerts"
for t in gantry-heartbeat.timer gantry-update-check.timer gantry-alert-flush.timer; do
  check "$t active" systemctl is-active --quiet "$t"
done
check "alert queue empty" bash -c '[ -z "$(ls -A /var/lib/gantry/alerts/queue 2>/dev/null)" ]'
for s in gantry-heartbeat gantry-secrets-check gantry-update-check; do
  r=$(systemctl show -p Result --value "$s.service")
  last=$(systemctl show -p ExecMainExitTimestamp --value "$s.service")
  if [ -z "$last" ]; then ok "$s: not run yet this boot"; elif [ "$r" = success ]; then ok "$s: last run succeeded"; else bad "$s: last run $r"; fi
done

echo "== backup"
check "backup.timer active" systemctl is-active --quiet backup.timer
check "backup schedule from host.toml" bash -c 'grep -qx "OnCalendar=\*-\*-\* $(sed -n "s/^[[:space:]]*schedule = \"\([0-9:]*\)\".*/\1/p" /usr/share/gantry/host.toml | head -1):00" /usr/lib/systemd/system/backup.timer.d/gantry-schedule.conf'
r=$(systemctl show -p Result --value backup.service)
last=$(systemctl show -p ExecMainExitTimestamp --value backup.service)
if [ -z "$last" ]; then ok "backup: not run yet this boot"; elif [ "$r" = success ]; then ok "backup: last run succeeded"; else bad "backup: last run $r"; fi
check "VM service account token available" bash -c 'curl -sf -o /dev/null -H "Metadata-Flavor: Google" http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token'

echo "== launch"
check "launch-sync.timer active" systemctl is-active --quiet launch-sync.timer
r=$(systemctl show -p Result --value launch-sync.service)
last=$(systemctl show -p ExecMainExitTimestamp --value launch-sync.service)
if [ -z "$last" ]; then ok "launch-sync: not run yet this boot"; elif [ "$r" = success ]; then ok "launch-sync: last run succeeded"; else bad "launch-sync: last run $r"; fi
check "launch-sync reads host.toml from main" bash -c '! ls /run/systemd/system/launch-sync.service.d/ 2>/dev/null | grep -q .'
for u in $(systemctl list-units --plain --no-legend 'launch@*.service' | awk '{print $1}'); do
  check "$u active" systemctl is-active --quiet "$u"
done
check "launch-status.timer active" systemctl is-active --quiet launch-status.timer
if [ -n "$last" ]; then
  # Written by every sync, refreshed every minute, world-readable (D53).
  check "status file fresh and world-readable" bash -c '[ "$(stat -c %a /run/gantry/status.json)" = 644 ] && [ $(( $(date +%s) - $(date -d "$(jq -r .refreshed /run/gantry/status.json)" +%s) )) -lt 180 ]'
  check "launch ls works without sudo" bash -c 'launch ls >/dev/null'
fi
check "experiments listen only on loopback" bash -c '! ss -Htln | awk "{print \$4}" | grep -E ":10[0-9]{3}$" | grep -vE "^(127\.0\.0\.1|\[::1\]):"'

echo "== units"
failed=$(systemctl --failed --no-legend --plain | awk '{print $1}' | tr '\n' ' ')
if [ -z "$failed" ]; then ok "no failed units"; else bad "failed units: $failed"; fi

echo
if [ "$fail" -eq 0 ]; then echo "verify-host: all checks passed"; else echo "verify-host: FAILURES above"; fi
exit "$fail"
