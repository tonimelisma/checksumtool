#!/bin/sh
# Tests for script/stage post-merge: the squash merge it makes carries the PR's title and body and
# the attribution trailer, against a stand-in for gh that answers the REST calls.
# Run by script/verify.
set -u
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0
ok() { printf 'ok   %s\n' "$1"; }
bad() { printf 'FAIL %s\n' "$1"; fails=$((fails + 1)); }

git -C "$work" init -q repo

# The stand-in gh prints what GitHub's --jq would for an open PR #7, and records the merge call's
# arguments, one per line, in $MERGE.
mkdir "$work/bin"
cat >"$work/bin/gh" <<'STUB'
#!/bin/sh
case "$*" in
  *"-X PUT"*) for a in "$@"; do printf '%s\n' "$a"; done >"$MERGE"; echo merged; exit 0 ;;
esac
for a in "$@"; do last=$a; done
case "$last" in
  .default_branch) echo main ;;
  .merged) echo false ;;
  .head.sha) echo abc123 ;;
  .title) echo "chore: tidy" ;;
  '.body // ""') printf 'The body.\n' ;;
  .merge_commit_sha) echo def456 ;;
  *'"not started"'*) echo done ;;
  *length*) echo 0 ;;
esac
exit 0
STUB
chmod +x "$work/bin/gh"

run() { (cd "$work/repo" && PATH="$work/bin:$PATH" GH_REPO=o/r MERGE="$work/merge" STAGE_POLL=0 \
  "$root/script/stage" post-merge 7 >/dev/null 2>&1); }

if run; then ok "post-merge succeeds"; else bad "post-merge succeeds"; fi
if grep -qx 'commit_title=chore: tidy (#7)' "$work/merge" 2>/dev/null; then
  ok "the title is the PR's"
else
  bad "the title is the PR's"
fi
# The message argument spans lines: the body, a blank line, the trailer.
if [ "$(grep -A 2 -x 'commit_message=The body.' "$work/merge" 2>/dev/null | sed -n 3p)" = \
  "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>" ]; then
  ok "the message is the body, then the trailer"
else
  bad "the message is the body, then the trailer: $(cat "$work/merge" 2>/dev/null)"
fi
(cd "$work/repo" && PATH="$work/bin:$PATH" GH_REPO=o/r MERGE="$work/merge" STAGE_POLL=0 \
  STAGE_TRAILER='' "$root/script/stage" post-merge 7 >/dev/null 2>&1)
if grep -q 'Co-Authored-By' "$work/merge" 2>/dev/null; then
  bad "an empty STAGE_TRAILER adds none"
else
  ok "an empty STAGE_TRAILER adds none"
fi

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
