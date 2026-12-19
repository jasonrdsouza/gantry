# Helpers for the posture checks in /usr/lib/gantry/posture.d (D85).
# Sourced, not executed. Each check prints ok/warn/FAIL lines (see
# launch/internal/posture for the contract) and exits 0.
# shellcheck shell=bash
. /usr/libexec/gantry/lib.sh

ok()   { echo "ok $*"; }
warn() { echo "warn $*"; }
bad()  { echo "FAIL $*"; }

# tls_host: the name to ask Caddy for. Every box serves ping.<domain>.
tls_host() { echo "ping.$(cfg caddy domain)"; }

# tls_hosts: every HTTPS name Caddy serves on this box, one per line:
# ping.<domain>, each experiment's URL and the log viewer's, from the
# status file (launch-sync writes it every few minutes).
tls_hosts() {
  {
    tls_host
    jq -r '(.experiments[]?.url), .logs_url | strings | select(startswith("https://"))' \
      "${GANTRY_STATUS:-/run/gantry/status.json}" 2>/dev/null | sed -E 's#^https://##; s#[/:].*##'
  } | awk 'NF && !seen[$0]++'
}

# tls_probe HOST [openssl s_client options]: one handshake with Caddy on
# this box for HOST, printing s_client's report. Read-only; 20 seconds at
# most.
tls_probe() {
  local host=$1; shift
  timeout 20 openssl s_client -connect 127.0.0.1:443 -servername "$host" "$@" </dev/null 2>&1
}

# sshd_opt NAME: sshd's effective value of one option (sshd -T), lowercase
# name, every line of it.
sshd_opt() { sshd -T 2>/dev/null | awk -v k="$1" 'tolower($1) == k { print $2 }'; }
