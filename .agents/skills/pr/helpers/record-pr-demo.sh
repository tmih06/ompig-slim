#!/usr/bin/env bash
# Record a PR demo with vhs (before/after pair when possible) into a media
# directory OUTSIDE the repo, and print the exact `gh --attach` commands.
# Recording media is never committed; attach it to the PR instead.
#
# Usage:
#   record-pr-demo.sh --doctor
#   record-pr-demo.sh --tape demo.tape [--label "After"] [--name after]
#   record-pr-demo.sh --before base.tape --after after.tape
#
# Tape contract: the tape contains an `Output <name>.gif` line (or .mp4).
# The helper copies the tape into the media dir, rewrites Output to the
# absolute media path, records there, and verifies the output file.
# Env: VHS_BIN, GH_BIN, PR_MEDIA_DIR (default $TMPDIR/ompig-pr-media/<branch>-<sha>),
#      OMPIG_SLIM_BIN (exported for tapes that drive the built binary).
set -euo pipefail

repo_root=$(git rev-parse --show-toplevel 2>/dev/null || pwd)
branch=$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unclear)
short_sha=$(git rev-parse --short HEAD 2>/dev/null || echo nosha)

find_vhs() {
  if [ -n "${VHS_BIN:-}" ]; then printf '%s\n' "$VHS_BIN"; return; fi
  if command -v vhs >/dev/null 2>&1; then command -v vhs; return; fi
  for candidate in "$HOME/go/bin/vhs" "$(go env GOPATH 2>/dev/null)/bin/vhs"; do
    if [ -n "$candidate" ] && [ -x "$candidate" ]; then printf '%s\n' "$candidate"; return; fi
  done
  return 1
}

doctor() {
  local fail=0 vhs_bin=""
  if vhs_bin=$(find_vhs); then
    printf 'vhs: %s (%s)\n' "$vhs_bin" "$("$vhs_bin" --version 2>/dev/null | head -1)"
  else
    printf 'vhs: MISSING — install: go install github.com/charmbracelet/vhs@latest (needs ffmpeg + ttyd at runtime)\n' >&2
    fail=1
  fi
  if command -v ffmpeg >/dev/null 2>&1; then
    printf 'ffmpeg: %s\n' "$(command -v ffmpeg)"
  else
    printf 'ffmpeg: MISSING — vhs needs it to render recordings\n' >&2
    fail=1
  fi
  if command -v ttyd >/dev/null 2>&1; then
    printf 'ttyd: %s\n' "$(command -v ttyd)"
  else
    printf 'ttyd: MISSING — install from https://github.com/tsl0922/ttyd/releases (vhs needs it to drive the terminal)\n' >&2
    fail=1
  fi
  # --attach landed in gh 2.99; a version check is deterministic, unlike
  # grepping --help through a pipe (SIGPIPE races).
  gh_version=$(gh --version 2>/dev/null | sed -n 's/.*version[^0-9]*\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\).*/\1/p' | head -1)
  if [ -n "$gh_version" ] && [ "$(printf '%s\n%s\n' '2.99.0' "$gh_version" | sort -V | head -1)" = '2.99.0' ]; then
    printf 'gh --attach: supported (gh %s)\n' "$gh_version"
  else
    printf 'gh --attach: MISSING — need gh >= 2.99, found %s\n' "${gh_version:-unknown}" >&2
    fail=1
  fi
  [ "$fail" -eq 0 ] && printf 'doctor: OK\n' || printf 'doctor: BLOCKED (fix the MISSING items above; report as a skip in PR Evidence)\n' >&2
  return "$fail"
}

tape_arg="" before_arg="" after_arg="" label="" name=""
while [ $# -gt 0 ]; do
  case "$1" in
    --doctor) doctor; exit $? ;;
    --tape) tape_arg=${2:?"--tape needs a .tape file"}; shift 2 ;;
    --before) before_arg=${2:?"--before needs a .tape file"}; shift 2 ;;
    --after) after_arg=${2:?"--after needs a .tape file"}; shift 2 ;;
    --label) label=$2; shift 2 ;;
    --name) name=$2; shift 2 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) printf 'unknown argument: %s (try --help)\n' "$1" >&2; exit 2 ;;
  esac
done

if [ -n "$tape_arg" ] && { [ -n "$before_arg" ] || [ -n "$after_arg" ]; }; then
  printf 'use either --tape alone, or --before/--after as a pair\n' >&2; exit 2
fi
if [ -z "$tape_arg" ] && { [ -z "$before_arg" ] || [ -z "$after_arg" ]; }; then
  printf 'nothing to record: pass --tape <file>, or --before <file> --after <file>\n' >&2; exit 2
fi

doctor >/dev/null || { doctor; exit 1; }
vhs_bin=$(find_vhs)

media_dir=${PR_MEDIA_DIR:-"${TMPDIR:-/tmp}/ompig-pr-media/$branch-$short_sha"}
case "$media_dir" in
  "$repo_root"|"$repo_root"/*)
    printf 'refusing in-repo media dir %s — recordings must live outside the repo\n' "$media_dir" >&2; exit 1 ;;
esac
mkdir -p "$media_dir"
media_dir=$(cd "$media_dir" && pwd)
case "$media_dir" in
  "$repo_root"|"$repo_root"/*)
    printf 'refusing in-repo media dir %s — recordings must live outside the repo\n' "$media_dir" >&2; exit 1 ;;
esac

export OMPIG_SLIM_BIN=${OMPIG_SLIM_BIN:-"$repo_root/bin/ompig-slim"}

record_one() { # tape label out_name -> prints output path
  local tape=$1 out_label=$2 out_name=$3
  [ -f "$tape" ] || { printf 'tape not found: %s\n' "$tape" >&2; return 1; }
  local base ext out_path work_tape
  base=${out_name:-$(basename "$tape" .tape)}
  if grep -m1 -E '^[[:space:]]*Output[[:space:]]' "$tape" | grep -q '\.mp4'; then ext=.mp4; else ext=.gif; fi
  out_path="$media_dir/$base$ext"
  work_tape="$media_dir/$base.copy.tape"
  # Rewrite the (single) Output directive to the absolute media path.
  awk -v out="$out_path" '
    BEGIN { done = 0 }
    /^[[:space:]]*Output[[:space:]]/ && !done { print "Output \"" out "\""; done = 1; next }
    { print }
    END { if (!done) { print "Output \"" out "\""; } }
  ' "$tape" > "$work_tape"
  printf 'recording %s (%s) -> %s\n' "$tape" "$out_label" "$out_path" >&2
  # Never trust a stale output: remove any previous recording first, fail
  # fast on an invalid tape, and fail on a non-zero vhs exit.
  rm -f "$out_path"
  if ! "$vhs_bin" validate "$work_tape" 1>&2; then
    printf 'tape failed validation: %s\n' "$work_tape" >&2; rm -f "$work_tape"; return 1
  fi
  if ! (cd "$media_dir" && "$vhs_bin" "$work_tape" 1>&2); then
    printf 'recording failed: %s\n' "$tape" >&2; rm -f "$work_tape"; return 1
  fi
  rm -f "$work_tape"
  [ -s "$out_path" ] || { printf 'vhs produced no output at %s\n' "$out_path" >&2; return 1; }
  if command -v ffprobe >/dev/null 2>&1; then
    printf 'recorded: %s (%s)\n' "$out_path" "$(ffprobe -v error -show_entries format=duration -of csv=p=0 "$out_path" 2>/dev/null || echo '?s')" >&2
  fi
  printf '%s\n' "$out_path"
}

attach_hint() { # file label
  local file=$1 lbl=$2
  printf "  %s pr edit <n> --attach '%s#%s'\n" "${GH_BIN:-gh}" "$file" "$lbl"
}

if [ -n "$tape_arg" ]; then
  out=$(record_one "$tape_arg" "${label:-After}" "$name")
  printf '\nrecorded (outside repo): %s\n' "$out"
  printf '\nattach to the PR (never commit it):\n'
  attach_hint "$out" "${label:-After}"
  printf 'or reference it from the body file as ![%s](./%s) and pass --attach on create/edit.\n' "${label:-After}" "$(basename "$out")"
else
  before_out=$(record_one "$before_arg" "Before" "before")
  after_out=$(record_one "$after_arg" "After" "after")
  printf '\nrecorded comparison (outside repo):\n  before: %s\n  after:  %s\n' "$before_out" "$after_out"
  printf '\nattach both to the PR (never commit them):\n'
  attach_hint "$before_out" "Before"
  attach_hint "$after_out" "After"
  printf 'or reference both from the body file as ![Before](./before.gif) / ![After](./after.gif) and pass --attach for each.\n'
fi
