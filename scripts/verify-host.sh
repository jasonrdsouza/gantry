#!/usr/bin/env bash
# Verify a running gantry box against its own host.toml. Read-only.
# Run after every install, switch or upgrade, as root:
#   ssh dsouza-lab sudo bash -s < scripts/verify-host.sh
# Prints one line per check and exits non-zero if any check fails.
#
# It runs the drift check's 13 host checks first, from the booted image's
# /usr/libexec/gantry/checks.sh (so it checks the box against that image's
# expectations, D59), then the checks that only make sense right after a
# change: services started, timers active, last runs succeeded.
set -uo pipefail

cfg=/usr/share/gantry/host.toml
lib=/usr/libexec/gantry/checks.sh
fail=0
# Value of a top-level or [section] key from the rendered host.toml.
get() { awk -v sec="$1" -v key="$2" '
  /^\[/ { cur = $0; gsub(/[][ ]/, "", cur); next }
  cur == sec && $1 == key { sub(/^[^=]*= */, ""); gsub(/^"|"$/, ""); print; exit }' "$cfg"; }

[ "$(id -u)" = 0 ] || { echo "run as root (sudo)"; exit 2; }
[ -r "$cfg" ] || { echo "FAIL $cfg missing: not a gantry image"; exit 1; }
[ -r "$lib" ] || { echo "FAIL $lib missing: this image predates the shared checks (D59)"; exit 1; }
# shellcheck source=../files/usr/libexec/gantry/checks.sh
. "$lib"

# The drift check's checks. A local test build is a warning here (D38).
CHECKS_LOCAL_OK=1 run_checks

echo "== image"
. /usr/lib/os-release
check "IMAGE_ID=gantry ($PRETTY_NAME)" test "${IMAGE_ID:-}" = gantry
booted=$(bootc status --format=json 2>/dev/null \
  | jq -r '.status.booted.image.image | "\(.transport):\(.image)"' 2>/dev/null)
# Once back on the registry, fail on anything a local test left behind.
if [[ "$booted" == registry:* ]]; then
  # Any image counts, unnamed build layers included. The one exception is
  # plain Fedora, which gantry-debug keeps (D38).
  check "no leftover test build images (sudo podman system prune -af --build)" bash -c 'out=$(podman images -a --format "{{.Repository}}") && ! grep -qvx "quay.io/fedora/fedora" <<< "${out:-quay.io/fedora/fedora}"'
  check "no leftover /var/tmp/gantry-src" test ! -e /var/tmp/gantry-src
fi

echo "== identity"
check "hostname is $(get '' hostname)" test "$(hostname)" = "$(get '' hostname)"
check "timezone is $(get '' timezone)" test "$(timedatectl show -p Timezone --value)" = "$(get '' timezone)"

echo "== admin and ssh"
u=$(get admin user)
check "admin user $u exists (uid 1000)" test "$(id -u "$u" 2>/dev/null)" = 1000
check "admin home owned by $u" test "$(stat -c %U "/var/home/$u" 2>/dev/null)" = "$u"
check "keys file in the image" test -s "/usr/share/gantry/ssh/$u.keys"
check "sshd running" systemctl is-active --quiet sshd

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
# D79: the log viewer. gatewayd only on its Unix socket, which only Caddy
# can open; the site behind the private password.
sock=/run/gantry/journal-gateway.sock
check "journal socket: root:caddy 0660, httpd_var_run_t (D79)" bash -c '[ "$(stat -c "%U:%G %a" "$0")" = "root:caddy 660" ] && ls -Z "$0" | grep -q httpd_var_run_t' "$sock"
check "gatewayd not listening on TCP (D79)" bash -c '! ss -ltn | grep -q ":19531 "'
# Read the whole answer, then look: `curl | grep -q` stops reading at the
# first match, curl then fails writing to the closed pipe, and with
# pipefail the check fails whenever grep wins that race.
check "gatewayd answers on its socket (D79)" bash -c 'out=$(curl -fsS --max-time 10 --unix-socket "$0" -H "Accept: application/json" -H "Range: entries=:-1:1" http://gatewayd/entries) && grep -q __CURSOR <<< "$out"' "$sock"
check "an experiment's user can't reach the journal (D79)" bash -c '! systemd-run --wait -q -p DynamicUser=yes -p CollectMode=inactive-or-failed curl -sS --max-time 5 --unix-socket "$0" http://gatewayd/machine >/dev/null 2>&1' "$sock"
check "logs.$domain asks for the password (D79)" bash -c '[ "$(curl -s -o /dev/null -w "%{http_code}" --max-time 10 --resolve "logs.$0:443:127.0.0.1" "https://logs.$0/")" = 401 ]' "$domain"
check "journal is persistent" test -d /var/log/journal
# A secret must never reach the journal (the log viewer shows it, backups keep it).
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

echo "== drift check"
check "gantry-drift-check.timer active" systemctl is-active --quiet gantry-drift-check.timer
r=$(systemctl show -p Result --value gantry-drift-check.service)
last=$(systemctl show -p ExecMainExitTimestamp --value gantry-drift-check.service)
if [ -z "$last" ]; then ok "gantry-drift-check: not run yet this boot"; elif [ "$r" = success ]; then ok "gantry-drift-check: last run succeeded"; else bad "gantry-drift-check: last run $r"; fi

echo "== security posture"
check "gantry-posture.timer active" systemctl is-active --quiet gantry-posture.timer
check "posture checks installed" bash -c 'ls /usr/lib/gantry/posture.d/* >/dev/null'
r=$(systemctl show -p Result --value gantry-posture.service)
last=$(systemctl show -p ExecMainExitTimestamp --value gantry-posture.service)
if [ -z "$last" ]; then ok "gantry-posture: not run yet this boot"; elif [ "$r" = success ]; then ok "gantry-posture: last run succeeded"; else bad "gantry-posture: last run $r (sudo launch posture shows why)"; fi

echo "== backup"
check "gantry-backup.timer active" systemctl is-active --quiet gantry-backup.timer
check "backup schedule from host.toml" bash -c 'grep -qx "OnCalendar=\*-\*-\* $(sed -n "s/^[[:space:]]*schedule = \"\([0-9:]*\)\".*/\1/p" /usr/share/gantry/host.toml | head -1):00" /usr/lib/systemd/system/gantry-backup.timer.d/gantry-schedule.conf'
r=$(systemctl show -p Result --value gantry-backup.service)
last=$(systemctl show -p ExecMainExitTimestamp --value gantry-backup.service)
if [ -z "$last" ]; then ok "gantry-backup: not run yet this boot"; elif [ "$r" = success ]; then ok "gantry-backup: last run succeeded"; else bad "gantry-backup: last run $r"; fi
# The key's type and account only, never its private part (D71).
check "backup key is a service-account key" bash -c 'jq -e ".type == \"service_account\" and (.client_email | endswith(\".iam.gserviceaccount.com\"))" "$(sed -n "s/^[[:space:]]*credentials_file = \"\([^\"]*\)\".*/\1/p" /usr/share/gantry/host.toml)" >/dev/null'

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
  # D73: a sample a minute, with network counters from the default route.
  check "history recorded this minute (D73)" bash -c '[ $(( $(date +%s) - $(jq ".minutes[-1].t" /var/lib/gantry/history/history.json) )) -lt 180 ] && jq -e ".last.iface != null" /var/lib/gantry/history/history.json >/dev/null'
  # D75: a sample every minute since boot, syncs included (a gap over 90 s
  # is a missed minute).
  check "history has no missed minutes since boot (D75)" bash -c 'jq -e --argjson boot $(( $(date +%s) - $(cut -d. -f1 /proc/uptime) + 120 )) "[.minutes[].t | select(. > \$boot)] | [range(1; length) as \$i | .[\$i] - .[\$i-1]] | all(. <= 90)" /var/lib/gantry/history/history.json >/dev/null'
  check "status carries the history summary" jq -e '.history.buckets | length == 288' /run/gantry/status.json
  check "launch ls works without sudo" bash -c 'launch ls >/dev/null'
fi
check "experiments listen only on loopback" bash -c '! ss -Htln | awk "{print \$4}" | grep -E ":10[0-9]{3}$" | grep -vE "^(127\.0\.0\.1|\[::1\]):"'
# The loopback rule, tried for real (D106): curl's exit 7 is "connection
# refused", so a probe that failed to start can't pass. Root connects to
# the same port first, so a dead port can't pass either.
port=$(ss -Htln | awk '{print $4}' | sed -nE 's/^127\.0\.0\.1:(10[0-9]{3})$/\1/p' | head -1)
if [ -n "$port" ]; then
  check "root reaches an experiment's port ($port)" curl -s -o /dev/null --max-time 5 "http://127.0.0.1:$port/"
  check "an experiment's user can't (D97)" bash -c 'systemd-run --wait -q -p DynamicUser=yes -p CollectMode=inactive-or-failed curl -s -o /dev/null --max-time 5 "http://127.0.0.1:$0/"; [ $? = 7 ]' "$port"
else
  echo "skip loopback probe: no experiment is listening"
fi

echo "== units"
failed=$(systemctl --failed --no-legend --plain | awk '{print $1}' | tr '\n' ' ')
if [ -z "$failed" ]; then ok "no failed units"; else bad "failed units: $failed"; fi

echo
if [ "$fail" -eq 0 ]; then echo "verify-host: all checks passed"; else echo "verify-host: FAILURES above"; fi
exit "$fail"
