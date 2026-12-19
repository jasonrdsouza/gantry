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

# tls_probe [openssl s_client options]: one handshake with Caddy on this
# box, printing s_client's report. Read-only; 20 seconds at most.
tls_probe() {
  timeout 20 openssl s_client -connect 127.0.0.1:443 -servername "$(tls_host)" "$@" </dev/null 2>&1
}

# sshd_opt NAME: sshd's effective value of one option (sshd -T), lowercase
# name, every line of it.
sshd_opt() { sshd -T 2>/dev/null | awk -v k="$1" 'tolower($1) == k { print $2 }'; }
