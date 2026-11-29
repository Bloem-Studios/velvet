#!/bin/sh
# Guard tests for build-images.sh. Each runs the script inside a temporary git
# worktree; every guard fires before any docker build, so docker is not needed.
set -u

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
script="$here/build-images.sh"
repo=$(git -C "$here" rev-parse --show-toplevel)
tmp=$(mktemp -d)
n=0
failed=0

cleanup() {
  for d in "$tmp"/wt*; do
    [ -d "$d" ] && git -C "$repo" worktree remove --force "$d" >/dev/null 2>&1
  done
  for b in $(git -C "$repo" branch --list 'bi-test-*' --format '%(refname:short)'); do
    git -C "$repo" branch -D "$b" >/dev/null 2>&1
  done
  [ "$made_tag" -eq 1 ] && git -C "$repo" tag -d v0.1.0-beta.2 >/dev/null 2>&1
  rm -rf "$tmp"
}
made_tag=0
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# A fake docker on PATH for every test: if a guard breaks, the script stops at
# the first docker call (exit 99) instead of building real images.
mkdir "$tmp/fakebin"
printf '#!/bin/sh\necho FAKE-DOCKER-REACHED >&2\nexit 99\n' >"$tmp/fakebin/docker"
chmod +x "$tmp/fakebin/docker"
PATH="$tmp/fakebin:$PATH"

# new_wt: creates a clean worktree on a temp branch at HEAD; sets $wt.
new_wt() {
  n=$((n + 1))
  wt="$tmp/wt$n"
  git -C "$repo" worktree add -q -b "bi-test-$$-$n" "$wt" HEAD
}

commit_change() { # file
  printf '\n// test change\n' >>"$wt/$1"
  git -C "$wt" add "$1"
  git -C "$wt" commit -q -m "test change"
}

# expect <name> <message-substring>: runs the script in $wt, wants exit 1 + message.
expect() {
  out=$(cd "$wt" && sh "$script" 2>&1)
  rc=$?
  if [ "$rc" -eq 1 ] && printf '%s' "$out" | grep -qF -- "$2"; then
    echo "PASS: $1"
  else
    echo "FAIL: $1 (exit $rc, wanted 1 with '$2')"
    printf '%s\n' "$out" | sed 's/^/    /'
    failed=1
  fi
}

test_refuses_dirty_tree() {
  new_wt
  echo x >"$wt/stray-file.txt"
  expect test_refuses_dirty_tree "uncommitted changes"
}

test_ignores_gitignored_scratch() {
  new_wt
  # Scratch dirs ignore themselves with a "*" .gitignore of their own.
  mkdir -p "$wt/.superpowers/sdd"
  echo '*' >"$wt/.superpowers/sdd/.gitignore"
  echo x >"$wt/.superpowers/sdd/scratch.txt"
  # A fake docker stops the script at the first build, proving all guards passed.
  out=$(cd "$wt" && sh "$script" 2>&1)
  rc=$?
  if [ "$rc" -eq 99 ] && printf '%s' "$out" | grep -qF FAKE-DOCKER-REACHED; then
    echo "PASS: test_ignores_gitignored_scratch"
  else
    echo "FAIL: test_ignores_gitignored_scratch (exit $rc)"; printf '%s\n' "$out" | sed 's/^/    /'; failed=1
  fi
}

test_refuses_stale_upstream_release() {
  if git -C "$repo" rev-parse -q --verify refs/tags/v0.1.0-beta.2 >/dev/null; then
    echo "SKIP: test_refuses_stale_upstream_release (tag v0.1.0-beta.2 already exists)"
    return
  fi
  new_wt
  made_tag=1
  git -C "$wt" tag v0.1.0-beta.2
  expect test_refuses_stale_upstream_release \
    "upstream-release.env says v0.1.0-beta.1 but the branch contains v0.1.0-beta.2"
  git -C "$repo" tag -d v0.1.0-beta.2 >/dev/null 2>&1
  made_tag=0
}

test_refuses_changed_web_dependencies() {
  new_wt
  commit_change apps/web/package-lock.json
  expect test_refuses_changed_web_dependencies "web dependencies changed since v0.1.0-beta.1"
}

test_refuses_schema_change() {
  new_wt
  commit_change apps/server/internal/storage/migrations_registry.go
  expect test_refuses_schema_change "schema changed since v0.1.0-beta.1"
}

test_refuses_dirty_tree
test_ignores_gitignored_scratch
test_refuses_stale_upstream_release
test_refuses_changed_web_dependencies
test_refuses_schema_change

[ "$failed" -eq 0 ] && echo "ALL PASS" || echo "SOME FAILED"
exit "$failed"
