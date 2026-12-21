#!/usr/bin/env bash
# Reminders for what ages without anything failing (D70), from
# pins-check.yml:
#   - BOT_TOKEN's expiry: an issue 30 days ahead, closed once it's renewed.
#   - The pins no bot moves: cosign (cosign-release in build.yml and
#     signature-test.yml), bootc-image-builder (BIB in iso.yml) and gitleaks
#     (GITLEAKS_IMAGE in build.yml, D95). An issue
#     when upstream has something newer, closed once the pin catches up.
#     Both are pinned on purpose, so a person decides; the title names the
#     newest version, so closing the issue without moving the pin silences
#     that version until a newer one ships.
# One issue per condition, labelled `reminder`.
#   GH_TOKEN (issues: write), GH_REPO, BOT (BOT_TOKEN's value)
#   DRY_RUN=1: print what it would open or close, change nothing (PRs).
set -euo pipefail
label=reminder
dry=${DRY_RUN:-}
wf=.github/workflows

issues=$(gh issue list --label "$label" --state all --limit 200 --json number,title,state)

# clear_ <title prefix> <comment> [title to keep]: close open reminders for one thing.
clear_() {
  local n
  for n in $(jq -r --arg p "$1" --arg keep "${3:-}" \
      '.[] | select(.state == "OPEN" and (.title | startswith($p)) and .title != $keep) | .number' <<< "$issues"); do
    echo "  close #$n: $2"
    [ -n "$dry" ] || gh issue close "$n" --comment "$2" >/dev/null
  done
}

# raise <title prefix> <title> <body> <open|any>: open one reminder, closing
# older ones for the same thing. With "any", a closed issue of the same title
# also counts (closed = seen, don't reopen).
raise() {
  local prefix=$1 title=$2 body=$3 scope=$4 n
  clear_ "$prefix" "Superseded by \"$title\"." "$title"
  n=$(jq -r --arg t "$title" --arg s "$scope" \
      'map(select(.title == $t and ($s == "any" or .state == "OPEN"))) | .[0].number // empty' <<< "$issues")
  if [ -n "$n" ]; then echo "  already raised: #$n"; return; fi
  echo "  open: $title"
  [ -n "$dry" ] && return
  gh label create "$label" --color FBCA04 --description "opened by pins-check.yml; closes itself" --force >/dev/null
  gh issue create --label "$label" --title "$title" --body "$body" >/dev/null
}

# newer <a> <b>: true when version a sorts after b.
newer() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$1" ]; }

echo "== BOT_TOKEN"
if [ -z "${BOT:-}" ]; then
  [ -n "$dry" ] || { echo "::error::BOT_TOKEN isn't set" >&2; exit 1; }
  echo "  not available to this run; skipped"
else
  # GitHub sends the expiry with every call a fine-grained token makes. An
  # expired or revoked token fails here, and the run's failure issue says so.
  headers=$(curl -fsS -o /dev/null -D - -H "Authorization: Bearer $BOT" \
    "https://api.github.com/repos/$GH_REPO") \
    || { echo "::error::BOT_TOKEN was refused: expired or revoked? Renew it (see D70)" >&2; exit 1; }
  expires=$(sed -n 's/^github-authentication-token-expiration: *//Ip' <<< "$headers" | tr -d '\r')
  if [ -z "$expires" ]; then
    echo "  no expiry date"
    clear_ "BOT_TOKEN expires" "BOT_TOKEN no longer has an expiry date."
  else
    day=$(date -u -d "$expires" +%F)
    days=$(( ( $(date -d "$expires" +%s) - $(date +%s) ) / 86400 ))
    echo "  expires $day ($days days)"
    if [ "$days" -le 30 ]; then
      raise "BOT_TOKEN expires" "BOT_TOKEN expires $day" "$(printf '%s\n' \
        "The Actions secret \`BOT_TOKEN\` expires on **$day** ($days days). Without it, toolchain-bump and fedora-version-check can't open PRs." "" \
        "1. GitHub → Settings → Developer settings → Fine-grained tokens → the gantry bot token → **Regenerate token** (same permissions: this repo only, Contents and Pull requests read/write)." \
        "2. This repo → Settings → Secrets and variables → Actions → \`BOT_TOKEN\` → update it with the new value." "" \
        "This issue closes itself on the next weekly run (or run pins-check by hand).")" open
    else
      clear_ "BOT_TOKEN expires" "Renewed: BOT_TOKEN now expires $day."
    fi
  fi
fi

echo "== cosign"
pinned=$(sed -nE 's/^ *cosign-release: *(v[0-9][0-9.]*).*/\1/p' "$wf/build.yml" "$wf/signature-test.yml" | sort -u)
[ "$(wc -l <<< "$pinned")" -eq 1 ] && [ -n "$pinned" ] \
  || { echo "::error::cosign-release should be one version in build.yml and signature-test.yml, found: $(tr '\n' ' ' <<< "$pinned")" >&2; exit 1; }
newest=$(gh api repos/sigstore/cosign/releases/latest --jq .tag_name)
echo "  pinned $pinned, newest $newest"
if newer "$newest" "$pinned"; then
  raise "cosign " "cosign $newest is out (pinned $pinned)" "$(printf '%s\n' \
    "CI signs the image with cosign $pinned (\`cosign-release\` in build.yml and signature-test.yml). $newest is out: https://github.com/sigstore/cosign/releases/tag/$newest" "" \
    "It's pinned because the box only reads the legacy signature format, which CI asks for with flags cosign has deprecated (\`--new-bundle-format=false --use-signing-config=false\`, D15)." "" \
    "To move it: read the release notes for changes to those flags, change \`cosign-release\` in both workflows, merge, then run signature-test (Actions → signature-test) to prove the box still accepts a signed image and refuses an unsigned one." "" \
    "If this version shouldn't be taken, close this issue; it won't reopen for $newest. It closes itself once the pin is $newest or later.")" any
else
  clear_ "cosign " "The pin is current: $pinned."
fi

echo "== gitleaks"
read -r gl_ref gl_pinned < <(sed -nE 's/^ *GITLEAKS_IMAGE: *(([^ :]+):(v[0-9][0-9.]*)@sha256:[0-9a-f]{64}).*/\1 \3/p' "$wf/build.yml")
[ -n "${gl_ref:-}" ] && [ -n "${gl_pinned:-}" ] \
  || { echo "::error::no 'GITLEAKS_IMAGE: <image>:<vX.Y.Z>@sha256:<digest>' line in build.yml" >&2; exit 1; }
newest=$(gh api repos/gitleaks/gitleaks/releases/latest --jq .tag_name)
echo "  pinned $gl_pinned, newest $newest"
if newer "$newest" "$gl_pinned"; then
  raise "gitleaks " "gitleaks $newest is out (pinned $gl_pinned)" "$(printf '%s\n' \
    "build.yml scans every push and PR for secrets with gitleaks $gl_pinned, pinned by digest. $newest is out: https://github.com/gitleaks/gitleaks/releases/tag/$newest" "" \
    "To move it: read the release notes, get the new tag's digest (\`skopeo inspect --format '{{.Digest}}' docker://ghcr.io/gitleaks/gitleaks:$newest\`), and open a PR that changes \`GITLEAKS_IMAGE\` in build.yml to \`ghcr.io/gitleaks/gitleaks:$newest@<digest>\`. The build on that PR runs the new scanner over the whole history." "" \
    "If this version shouldn't be taken, close this issue; it won't reopen for $newest. It closes itself once the pin is $newest or later.")" any
else
  clear_ "gitleaks " "The pin is current: $gl_pinned."
fi

echo "== bootc-image-builder"
read -r ref pin_date < <(sed -nE 's/^ *BIB: *([^ ]+@sha256:[0-9a-f]{64}) *# *([0-9]{4}-[0-9]{2}-[0-9]{2}).*/\1 \2/p' "$wf/iso.yml")
[ -n "${ref:-}" ] && [ -n "${pin_date:-}" ] \
  || { echo "::error::no 'BIB: <image>@sha256:<digest> # <YYYY-MM-DD>' line in iso.yml" >&2; exit 1; }
read -r latest_digest latest_created < <(skopeo inspect --no-tags --format '{{.Digest}} {{.Created}}' "docker://${ref%@*}:latest")
latest_date=${latest_created:0:10} # "2026-12-07 13:01:19 +0000 UTC"
echo "  pinned $pin_date, latest $latest_date ($latest_digest)"
if [[ "$latest_date" > "$pin_date" ]]; then
  raise "bootc-image-builder " "bootc-image-builder $latest_date is out (pinned $pin_date)" "$(printf '%s\n' \
    "iso.yml pins bootc-image-builder to its $pin_date image. A newer one is out: \`${ref%@*}@$latest_digest\` ($latest_date)." "" \
    "The pin is held because the 2026-12-07 image's rpm can't read a Fedora 45 package (osbuild/image-builder#2879, rpm-software-management/rpm#4413; D69). Check whether that's fixed, then open a PR that moves \`BIB\` in iso.yml (digest and date comment). The iso workflow runs on that PR, so it proves the new image before merge." "" \
    "If this image shouldn't be taken, close this issue; it won't reopen for $latest_date. It closes itself once the pin is this date or later.")" any
else
  clear_ "bootc-image-builder " "The pin is current: $pin_date."
fi
