#!/usr/bin/env bash
# Smoke test: run the image as a container and check its identity and key
# contents. Usage: smoke-test.sh <image>
set -euo pipefail
PODMAN=${PODMAN:-podman}   # CI sets PODMAN="sudo podman"
img=${1:?usage: smoke-test.sh <image>}

# The checks run inside the image; the script is fed on stdin.
$PODMAN run --rm -i --network=none --entrypoint /bin/bash "$img" -s <<'EOF'
set -uo pipefail
fail=0
check() { # check <description> <command...>
  local desc=$1; shift
  if "$@" >/dev/null 2>&1; then echo "ok   $desc"; else echo "FAIL $desc"; fail=1; fi
}
want() { sed -n "s/^$1 //p" /usr/share/gantry/toolchains.txt; }

. /usr/lib/os-release
check "IMAGE_ID=gantry"            test "$IMAGE_ID" = gantry
check "ID stays fedora"            test "$ID" = fedora
check "VERSION_ID kept"            test -n "${VERSION_ID:-}"
check "IMAGE_VERSION set"          test -n "${IMAGE_VERSION:-}"
check "os-release in brand orange" test "${ANSI_COLOR:-}" = "0;38;2;217;72;15"
check "LOGO=gantry, icon installed" bash -c '[ "$0" = gantry ] && test -s /usr/share/icons/hicolor/scalable/apps/gantry.svg' "${LOGO:-}"
check "launch-status may write the history (D73)" bash -c 'systemctl cat launch-status.service | grep -q "^ReadWritePaths=.* /var/lib/gantry/history"'
check "history directory declared"  bash -c 'systemd-tmpfiles --cat-config | grep -qE "^d /var/lib/gantry/history "'
check "launch may write the login message" bash -c 'systemctl cat launch-status.service launch-sync.service | grep -c "^ReadWritePaths=.* -/run/motd.d" | grep -qx 2'
check "error page shipped"         test -s /usr/share/gantry/www/error.html
check "log viewer shipped (D79)"   bash -c 'cd /usr/share/gantry/logs && test -s index.html && test -s app.js && test -s style.css'
check "gatewayd socket enabled, on gantry's Unix socket only (D79)" bash -c 'systemctl is-enabled -q systemd-journal-gatewayd.socket && systemctl cat systemd-journal-gatewayd.socket | grep -qx "ListenStream=/run/gantry/journal-gateway.sock" && systemctl cat systemd-journal-gatewayd.socket | grep -qx "SocketGroup=caddy"'
check "journal socket labelled for Caddy (D79)" bash -c 'matchpathcon /run/gantry/journal-gateway.sock | grep -q httpd_var_run_t'
check "packages"                   rpm -q caddy age git-core firewalld jq which tmux htop bootc systemd-journal-remote
check "/usr/local is in the image" test ! -L /usr/local
check "go $(want go)"              test "$(go version 2>&1 | awk '{print $3}')" = "go$(want go)"
check "esbuild $(want esbuild)"    test "$(esbuild --version 2>&1)" = "$(want esbuild)"
check "esbuild builds TSX (D104)"  bash -c 'echo "const n: number = 1; export const x = <b>{n}</b>" | esbuild --loader=tsx --minify | grep -q createElement'
check "no Node or npm (D104)"      bash -c '! command -v node && ! command -v npm && ! command -v npx'
check "launch"                     launch version
check "host.toml shipped, valid"   launch validate /usr/share/gantry/host.toml
check "no experiments in image"    bash -c '! grep -q "^\[\[experiment\]\]" /usr/share/gantry/host.toml'

# Rendered admin access (lockout guards). The container is throwaway, so
# creating users and host keys here changes nothing that ships.
u=$(awk '$1 == "u" {print $2}' /usr/lib/sysusers.d/gantry-admin.conf)
check "admin user rendered ($u)"   test -n "$u"
check "keys file has a key"        grep -q '^ssh-' "/usr/share/gantry/ssh/$u.keys"
# sshd (StrictModes) refuses the keys if any directory above them is
# group- or world-writable (D98).
check "keys path writable only by root, all the way up" bash -c "[ -z \"\$(find / /usr /usr/share /usr/share/gantry /usr/share/gantry/ssh /usr/share/gantry/ssh/$u.keys -maxdepth 0 \( -perm /022 -o ! -user root \))\" ]"
check "sysusers creates admin"     bash -c "systemd-sysusers && [ \"\$(id -u $u)\" = 1000 ] && id -nG $u | grep -qw wheel"
check "sudoers parses"             visudo -c -q
ssh-keygen -A >/dev/null 2>&1
check "sshd config parses"         sshd -t
eff=$(sshd -T -C "user=$u,host=example,addr=203.0.113.9" 2>&1)
grep -qi "^passwordauthentication " <<< "$eff" || { echo "sshd -T failed:"; echo "$eff" | head -20; }
for kv in "passwordauthentication no" "kbdinteractiveauthentication no" "permitrootlogin no" \
          "authenticationmethods publickey" "allowusers $u" "authorizedkeysfile /usr/share/gantry/ssh/%u.keys"; do
  check "sshd: $kv"                grep -qix "$kv" <<< "$eff"
done
check "timezone matches host.toml" grep -qx "timezone = \"$(readlink /etc/localtime | sed 's|.*/zoneinfo/||')\"" /usr/share/gantry/host.toml

# Networking and services (milestone 3).
check "firewalld config valid"     firewall-offline-cmd --check-config
check "default zone drops"         bash -c 'firewall-offline-cmd --zone=public --get-target | grep -qx DROP'
zone=$(firewall-offline-cmd --zone=public --list-all 2>/dev/null)
check "zone: no open ssh service"  bash -c '! grep -E "^\s*services:.*\bssh\b" <<< "$0"' "$zone"
check "zone: ssh only from ssh_from" bash -c 'grep -q "service name=\"ssh\"" <<< "$0" && ! grep -q "source address=\"0.0.0.0/0\"" <<< "$0"' "$zone"
check "caddy enabled (preset)"     systemctl is-enabled --quiet caddy.service
check "firewalld enabled (preset)" systemctl is-enabled --quiet firewalld.service
check "loopback rule enabled, refusing experiment ports to all but root and caddy (D97)" bash -c 'systemctl is-enabled --quiet gantry-loopback.service && grep -q "tcp dport 10000-10999 meta skuid != { root, caddy } reject" /usr/share/gantry/loopback.nft'
check "experiment sandbox shows only its own release and none of the box's state (D97)" bash -c 'u=/usr/lib/systemd/system/launch@.service; grep -qx "TemporaryFileSystem=/var/cache/launch:ro" $u && grep -qx "BindReadOnlyPaths=/var/cache/launch/releases/%i" $u && grep -qx "TemporaryFileSystem=/var/lib/gantry:ro /run/gantry:ro" $u'
hash=$(caddy hash-password --plaintext smoke-test-only 2>/dev/null)
check "Caddyfile validates"        env PRIVATE_AUTH_HASH="$hash" caddy validate --config /usr/share/gantry/Caddyfile
check "caddy unit uses gantry config" bash -c 'systemctl cat caddy.service | grep -qx "ExecStart=/usr/bin/caddy run --config /usr/share/gantry/Caddyfile"'
check "caddy never logs its environment" bash -c '! systemctl show caddy.service -p ExecStart --value | grep -q -- --environ'
check "caddy admin API off"        grep -qxE "[[:space:]]*admin off" /usr/share/gantry/Caddyfile
check "avahi disabled (preset)"    bash -c '! systemctl is-enabled --quiet avahi-daemon.service && ! systemctl is-enabled --quiet avahi-daemon.socket'
check "journald persistent"        grep -qx "Storage=persistent" /usr/lib/systemd/journald.conf.d/gantry.conf
check "mDNS/LLMNR off"             bash -c 'grep -qx "MulticastDNS=no" /usr/lib/systemd/resolved.conf.d/gantry.conf && grep -qx "LLMNR=no" /usr/lib/systemd/resolved.conf.d/gantry.conf'
check "admin has subuid range"     grep -qx "$u:524288:65536" /etc/subuid
check "admin has subgid range"     grep -qx "$u:524288:65536" /etc/subgid
check "gantry-debug installed"     bash -c 'test -x /usr/bin/gantry-debug && bash -n /usr/bin/gantry-debug'
check "gantry-sandbox installed"   bash -c 'test -x /usr/bin/gantry-sandbox && bash -n /usr/bin/gantry-sandbox'
check "gantry-sandbox refuses root" bash -c '! gantry-sandbox true 2>/dev/null'
# Alerts and checks (milestone 4).
for u in gantry-alert-flush.timer gantry-heartbeat.timer gantry-update-check.timer gantry-secrets-check.service; do
  check "$u enabled (preset)"      systemctl is-enabled --quiet "$u"
done
for u in bootc-fetch-apply-updates.service ostree-boot-complete.service gantry-heartbeat.service gantry-update-check.service gantry-secrets-check.service caddy.service; do
  # systemctl show needs a running manager; cat reads the unit and drop-ins.
  check "$u alerts on failure"     bash -c "systemctl cat $u 2>/dev/null | grep -qx 'OnFailure=gantry-alert@%n.service'"
done
check "units pass systemd-analyze verify" systemd-analyze verify --man=no \
  gantry-alert@caddy.service.service gantry-recover@caddy.service.service gantry-alert-flush.service \
  gantry-heartbeat.service gantry-update-check.service gantry-secrets-check.service
for s in alert heartbeat update-check secrets-check; do
  check "/usr/libexec/gantry/$s"   test -x "/usr/libexec/gantry/$s"
done
check "alert units pass the raw unit name (%i)" bash -c 'grep -q "alert fail %i$" /usr/lib/systemd/system/gantry-alert@.service && grep -q "alert recover %i$" /usr/lib/systemd/system/gantry-recover@.service'
check "alert is the Go binary"      bash -c 'head -c4 /usr/libexec/gantry/alert | grep -q ELF && /usr/libexec/gantry/alert 2>&1 | grep -q "^alert: usage:"'
# Signature policy (milestone 4b).
pol=/usr/share/containers/policy.json
check "policy.json is valid JSON"   jq -e . $pol
check "policy default rejects"      jq -e '.default == [{"type": "reject"}]' $pol
check "gantry must be key-signed"   jq -e '.transports.docker["ghcr.io/jasonrdsouza/gantry"][0] | .type == "sigstoreSigned" and .keyPath == "/usr/share/gantry/cosign.pub"' $pol
check "public key shipped"          bash -c 'grep -q "BEGIN PUBLIC KEY" /usr/share/gantry/cosign.pub'
check "local builds allowed (D38)"  jq -e '.transports["containers-storage"][""][0].type == "insecureAcceptAnything"' $pol
check "Fedora's two repos allowed"  jq -e '[.transports.docker["quay.io/fedora/fedora","quay.io/fedora/fedora-bootc"][0].type] == ["insecureAcceptAnything","insecureAcceptAnything"]' $pol
check "not all of quay.io/fedora"   jq -e '.transports.docker | has("quay.io/fedora") | not' $pol
check "no /etc policy shadows ours" test ! -e /etc/containers/policy.json
check "sigstore attachments on"     grep -q "use-sigstore-attachments: true" /usr/share/containers/registries.d/gantry.yaml
# launch (milestone 5).
check "SELinux module installed"    bash -c 'semodule -l | grep -qx gantry'
fc=/etc/selinux/targeted/contexts/files/file_contexts
check "Caddy may read rendered routes" grep -qE '^/var/cache/launch/caddy\(/\.\*\)\?\s.*:httpd_config_t:' $fc
check "Caddy and systemd may read releases" grep -qE '^/var/cache/launch/releases\(/\.\*\)\?\s.*:usr_t:' $fc
check "launch@ alerts on failure"   grep -qx 'OnFailure=gantry-alert@%n.service' /usr/lib/systemd/system/launch@.service
check "launch@ is sandboxed"        bash -c 'for k in DynamicUser=yes ProtectSystem=strict ProtectHome=yes PrivateTmp=yes NoNewPrivileges=yes MemoryDenyWriteExecute=yes CapabilityBoundingSet= "StateDirectory=launch/%i"; do grep -qx "$k" /usr/lib/systemd/system/launch@.service || exit 1; done'
check "launch-sync.timer enabled (preset)" systemctl is-enabled --quiet launch-sync.timer
check "launch-sync alerts and recovers" bash -c 'systemctl cat launch-sync.service | grep -qx "OnFailure=gantry-alert@%n.service" && systemctl cat launch-sync.service | grep -qx "OnSuccess=gantry-recover@%n.service"'
check "sync interval from host.toml" bash -c 'grep -qx "OnUnitInactiveSec=$(sed -n "s/^[[:space:]]*sync_interval = \"\(.*\)\".*/\1/p" /usr/share/gantry/host.toml)" /usr/lib/systemd/system/launch-sync.timer.d/gantry-interval.conf'
check "launch-status.timer enabled (preset)" systemctl is-enabled --quiet launch-status.timer
check "gantry-backup.timer enabled (preset)" systemctl is-enabled --quiet gantry-backup.timer
check "backup alerts and recovers" bash -c 'systemctl cat gantry-backup.service | grep -qx "OnFailure=gantry-alert@%n.service" && systemctl cat gantry-backup.service | grep -qx "OnSuccess=gantry-recover@%n.service"'
check "backup units pass systemd-analyze verify" systemd-analyze verify --man=no gantry-backup.service gantry-backup.timer
check "gantry-drift-check.timer enabled (preset)" systemctl is-enabled --quiet gantry-drift-check.timer
check "drift-check alerts and recovers" bash -c 'systemctl cat gantry-drift-check.service | grep -qx "OnFailure=gantry-alert@%n.service" && systemctl cat gantry-drift-check.service | grep -qx "OnSuccess=gantry-recover@%n.service"'
check "drift units pass systemd-analyze verify" systemd-analyze verify --man=no gantry-drift-check.service gantry-drift-check.timer
check "drift schedule from host.toml" grep -q '^OnCalendar=' /usr/lib/systemd/system/gantry-drift-check.timer.d/gantry-schedule.conf
check "checks library parses and defines all 13 checks" bash -c 'bash -n /usr/libexec/gantry/checks.sh && . /usr/libexec/gantry/checks.sh && for f in check_etc check_deployment check_var check_homes check_units check_kargs check_firewall check_sshd check_accounts check_selinux check_usr check_listeners check_setuid run_checks; do declare -F $f >/dev/null || exit 1; done'
check "gantry-posture.timer enabled (preset)" systemctl is-enabled --quiet gantry-posture.timer
check "gantry-posture alerts and recovers" bash -c 'systemctl cat gantry-posture.service | grep -qx "OnFailure=gantry-alert@%n.service" && systemctl cat gantry-posture.service | grep -qx "OnSuccess=gantry-recover@%n.service"'
check "gantry-posture can't read secrets (D103)" bash -c 'systemctl cat gantry-posture.service | grep -qx "InaccessiblePaths=-/etc/gantry/secrets"'
check "posture units pass systemd-analyze verify" systemd-analyze verify --man=no gantry-posture.service gantry-posture.timer
check "posture directory declared (D85)" bash -c 'systemd-tmpfiles --cat-config | grep -qE "^d /var/lib/gantry/posture "'
check "posture checks shipped, executable, with titles" bash -c 'n=0; for f in /usr/lib/gantry/posture.d/*; do [ -x "$f" ] && bash -n "$f" && grep -q "^# title: " "$f" || exit 1; n=$((n+1)); done; [ "$n" -ge 18 ]'
check "posture tools present" bash -c 'command -v openssl && command -v ssh-keygen && command -v sshd && command -v update-crypto-policies && command -v rpm && command -v trust && command -v curl && command -v jq && test -s /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem'
check "govulncheck shipped (D90)" bash -c '/usr/libexec/gantry/govulncheck -h 2>&1 | grep -q "known vulnerabilities"'
check "launch posture documented" bash -c 'launch help | grep -q "  posture "'
check "drift.conf names the admin and image" bash -c 'grep -q "^admin " /usr/share/gantry/drift.conf && grep -q "^image " /usr/share/gantry/drift.conf'
check "sshd offers no 256-bit-curve host key (D109)" test "$(sshd -T 2>/dev/null | sed -n 's/^hostkey //Ip' | sort | paste -sd' ' -)" = "/etc/ssh/ssh_host_mldsa44_ed25519_key /etc/ssh/ssh_host_rsa_key"
check "sshd drop-in sets no AuthorizedKeysCommand" bash -c '! grep -qi AuthorizedKeysCommand /etc/ssh/sshd_config.d/40-gantry.conf'
check "backup tools present" bash -c 'command -v tar && command -v age && command -v journalctl' 
check "launch units pass systemd-analyze verify" systemd-analyze verify --man=no launch-sync.service launch-sync.timer launch-status.service launch-status.timer
check "launch sync is documented"   bash -c 'launch help | grep -q "rollback --clear"'
check "launch ls/logs/shell/add/rm documented" bash -c 'h=$(launch help); for c in "ls \[--json\]" "logs \[-f\]" "shell <name>" "add <repo>" "rm <name>"; do grep -q "  $c" <<< "$h" || exit 1; done'
check "status file dir declared (D53)" grep -qE '^d /run/gantry +0755 root root' /usr/lib/tmpfiles.d/gantry.conf
# systemctl treats /run/systemd/system as "systemd is running", so these
# checks create it last and remove it afterwards.
mkdir -p /run/systemd/system/launch@smoke.service.d /var/cache/launch/caddy /tmp/exp
printf '[Service]\nEnvironment=PORT=10000\nSocketBindAllow=tcp:10000\nSocketBindDeny=any\nExecStart=/usr/bin/sh -c "sleep 1"\n' > /run/systemd/system/launch@smoke.service.d/50-launch.conf
check "launch@ passes systemd-analyze verify" systemd-analyze verify --man=no launch@smoke.service
printf 'smoke.example.test {\n\timport gantry_common\n\timport gantry_private\n\treverse_proxy 127.0.0.1:10000\n}\n' > /var/cache/launch/caddy/smoke.caddy
domain=$(sed -n 's/^[[:space:]]*domain = "\([^"]*\)".*/\1/p' /usr/share/gantry/host.toml)
check "Caddy serves ping.$domain (D52)" bash -c 'env PRIVATE_AUTH_HASH="$0" caddy adapt --config /usr/share/gantry/Caddyfile | jq -e --arg h "ping.$1" "[.. | .host? // empty | .[]] | index(\$h)"' "$hash" "$domain"
check "experiment sites get the error page (D72)" bash -c 'env PRIVATE_AUTH_HASH="$0" caddy adapt --config /usr/share/gantry/Caddyfile | jq -e "[.. | .errors? // empty | .. | .root? // empty] | index(\"/usr/share/gantry/www\")"' "$hash"
check "Caddyfile imports experiment routes" bash -c 'env PRIVATE_AUTH_HASH="$0" caddy adapt --config /usr/share/gantry/Caddyfile | jq -e "[.. | .host? // empty | .[]] | index(\"smoke.example.test\")"' "$hash"
printf 'build = "go build -o bin/smoke ."\nrun = "./bin/smoke"\n' > /tmp/exp/launch.toml
check "launch validate-manifest"    launch validate-manifest /tmp/exp
rm -rf /run/systemd/system
exit $fail
EOF
# podman replaces /etc/hostname in running containers, so read the image's
# own file from an exported (never started) container.
cid=$($PODMAN create "$img")
img_hostname=$($PODMAN export "$cid" | tar -xO etc/hostname)
$PODMAN rm "$cid" >/dev/null
want=$($PODMAN run --rm --network=none --entrypoint /bin/sed "$img" -n 's/^hostname = "\(.*\)"$/\1/p' /usr/share/gantry/host.toml)
if [ "$img_hostname" = "$want" ]; then echo "ok   hostname matches host.toml ($want)"; else echo "FAIL hostname: image has '$img_hostname', host.toml says '$want'"; exit 1; fi
echo "smoke test: ok"
