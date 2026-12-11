#!/usr/bin/env bash
# Fail loudly, recover quietly, for scheduled workflows: a failed run opens
# (or comments on) one issue titled "$TITLE"; the next good run closes it.
# Uses GH_TOKEN (the workflow's own token, issues: write).
#   RESULT=failure|success TITLE="toolchain-bump failed" RUN_URL=... report-run.sh
set -euo pipefail
label=workflow-failed
existing=$(gh issue list --label "$label" --state open --json number,title \
  --jq "map(select(.title == \"$TITLE\")) | .[0].number // empty")
case "$RESULT" in
  failure)
    gh label create "$label" --color B60205 --description "a scheduled workflow failed" --force >/dev/null
    if [ -n "$existing" ]; then
      gh issue comment "$existing" --body "Failed again ($GITHUB_EVENT_NAME): $RUN_URL"
    else
      gh issue create --title "$TITLE" --label "$label" --body "$(printf '%s\n' \
        "\`$GITHUB_WORKFLOW\` failed ($GITHUB_EVENT_NAME)." "" "Run: $RUN_URL" "" \
        "This issue closes itself when the next run succeeds.")"
    fi ;;
  success)
    [ -n "$existing" ] && gh issue close "$existing" --comment "Recovered: $RUN_URL"
    ;;
esac
exit 0
