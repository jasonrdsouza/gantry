# Shared helpers for gantry's host scripts. Sourced, not executed.
# shellcheck shell=bash

GANTRY_CFG=/usr/share/gantry/host.toml

# cfg <section> <key>: a value from the image's host.toml ('' = top level).
cfg() {
  awk -v sec="$1" -v key="$2" '
    /^\[/ { cur = $0; gsub(/[][ ]/, "", cur); next }
    cur == sec && $1 == key { sub(/^[^=]*= */, ""); gsub(/^"|"$/, ""); print; exit }' "$GANTRY_CFG"
}

# gh_api <METHOD> <path> [body-file]
# Calls the GitHub REST API with the alert token. The token reaches curl on
# stdin (never argv or the environment), so it can't show up in ps or logs.
# Writes the response body to $GH_BODY and headers to $GH_HEADERS, and prints
# the HTTP status ("000" if the API was unreachable).
gh_api() {
  local method=$1 path=$2 data=${3:-}
  local token_file=${CREDENTIALS_DIRECTORY:-/nonexistent}/alert-token
  [ -r "$token_file" ] || { echo "000"; return 0; }
  local -a args=(-sS -K - -X "$method" -o "$GH_BODY" -D "$GH_HEADERS" -w '%{http_code}'
    --max-time 30 -H 'Accept: application/vnd.github+json' -H 'X-GitHub-Api-Version: 2022-11-28')
  [ -n "$data" ] && args+=(-H 'Content-Type: application/json' --data-binary "@$data")
  printf 'header = "Authorization: Bearer %s"\n' "$(tr -d '\n' < "$token_file")" |
    curl "${args[@]}" "https://api.github.com$path" 2>/dev/null || true
}

gh_init() {
  GH_BODY=$(mktemp) GH_HEADERS=$(mktemp)
  trap 'rm -f "$GH_BODY" "$GH_BODY.req" "$GH_HEADERS"' EXIT
}

# Lines that look like secret values never leave the box (D31).
redact() {
  sed -E 's/(github_pat_|ghp_|gho_|ghs_)[A-Za-z0-9_]+/[redacted]/g;
          s/\$2[aby]\$[0-9]{2}\$[./A-Za-z0-9]{53}/[redacted]/g;
          s/^(.*[A-Z_]*(HASH|TOKEN|SECRET|PASSWORD|KEY)=).*/\1[redacted]/'
}
