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
# ping.<domain>, each experiment's URL and other domains (D111), and the
# log viewer's, from the status file (launch-sync writes it every few minutes).
tls_hosts() {
  {
    tls_host
    jq -r '(.experiments[]? | .url, (.domains[]? | "https://" + .)), .logs_url | strings | select(startswith("https://"))' \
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

# key_name: names the key in `openssl pkey -noout -text_pub` output on
# stdin: P-256, P-384, P-521, Ed25519, RSA-<bits>, ML-DSA, or nothing.
key_name() {
  local text; text=$(cat)
  case "$text" in
    *ML-DSA*) echo ML-DSA ;;
    *ED25519*) echo Ed25519 ;;
    *"NIST CURVE: "*) sed -n 's/^NIST CURVE: //p' <<< "$text" ;;
    *Modulus:*) sed -nE 's/^.*Public-Key: \(([0-9]+) bit.*/RSA-\1/p' <<< "$text" ;;
  esac
}

# key_strong NAME: not on a 256-bit elliptic curve, which the NSA's
# advisory of 2026-12-01 steers everyone off, and not RSA under 3072.
key_strong() {
  case "$1" in
    ML-DSA|P-384|P-521) return 0 ;;
    RSA-*) [ "${1#RSA-}" -ge 3072 ] ;;
    *) return 1 ;;
  esac
}

# ssh_key_name "TYPE BASE64 ...": the same names, for an OpenSSH public key.
ssh_key_name() {
  local bits
  case "$1" in
    ssh-mldsa*) echo ML-DSA ;;
    ssh-rsa*) read -r bits _ < <(ssh-keygen -lf - <<< "$1" 2>/dev/null); echo "RSA-${bits:-0}" ;;
    ssh-ed25519*|sk-ssh-ed25519*) echo Ed25519 ;;
    ecdsa-sha2-nistp*|sk-ecdsa-sha2-nistp*) sed -E 's/^[a-z0-9-]*nistp([0-9]+).*/P-\1/' <<< "$1" ;;
    *) echo "${1%% *}" ;;
  esac
}
