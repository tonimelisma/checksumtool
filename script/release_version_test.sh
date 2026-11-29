#!/bin/sh
# Tests for script/release-version against throwaway git repositories. Run by script/verify.
# Validates: CT-082
set -u
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0

# repo <series> <tag>...: a repository whose first commit carries the tags and whose second
# commit, HEAD, has VERSION set to the series.
repo() {
  rm -rf "$work/r"
  mkdir -p "$work/r"
  series=$1
  shift
  (
    cd "$work/r" && git init -q -b main
    g() { git -c user.email=t@example.com -c user.name=t "$@"; }
    echo old >file && g add file && g commit -qm one
    for t in "$@"; do g tag "$t"; done
    printf '%s\n' "$series" >VERSION && g add VERSION && g commit -qm two
  )
}
run() { (cd "$work/r" && "$here/release-version" "$(git rev-parse HEAD)") >"$work/out" 2>"$work/err"; }
expect() { # <name> <expected stdout lines, joined by spaces>
  if run && [ "$(tr '\n' ' ' <"$work/out" | sed 's/ $//')" = "$2" ]; then echo "ok   $1"
  else echo "FAIL $1"; cat "$work/out" "$work/err"; fails=$((fails + 1)); fi
}
refuse() { # <name> <text in the error>
  if run; then echo "FAIL $1 (passed)"; cat "$work/out" "$work/err"; fails=$((fails + 1))
  elif grep -q -- "$2" "$work/err"; then echo "ok   $1"
  else echo "FAIL $1 (no '$2')"; cat "$work/err"; fails=$((fails + 1)); fi
}

repo 3.5 v3.5.1 v3.5.3 v3.4.9
expect "the next patch of the series" "version=v3.5.4 create_tag=true latest=true"

repo 3.6 v3.5.3
expect "a new minor series starts at .0" "version=v3.6.0 create_tag=true latest=true"

repo 4.0 v3.5.3
expect "a new major series starts at .0" "version=v4.0.0 create_tag=true latest=true"

repo 1.0
expect "no tags yet" "version=v1.0.0 create_tag=true latest=true"

repo 3.4 v3.4.9 v3.5.3
refuse "a series below the highest tag" "v3.4.10 is not higher than v3.5.3"

repo 3.5 v3.5.3
(cd "$work/r" && git -c user.email=t@example.com -c user.name=t tag v3.5.4 HEAD)
expect "a commit already tagged finishes that release" "version=v3.5.4 create_tag=false latest=true"

repo 3.5 v3.5.3
(cd "$work/r" && git checkout -q --detach HEAD~1 && printf '3.5\n' >VERSION && git add VERSION &&
  git -c user.email=t@example.com -c user.name=t commit -qm side && git tag v3.5.9 main)
refuse "a commit that does not contain the highest tag" "does not contain v3.5.9"

for bad in "3" "3.5.1" "v3.5" "03.5" "3.5 # x"; do
  repo "$bad" v3.5.3
  refuse "VERSION '$bad' is refused" "VERSION must be one line MAJOR.MINOR"
done

if [ "$fails" != 0 ]; then
  echo "release-version tests: $fails failed"
  exit 1
fi
echo "release-version tests: ok"
