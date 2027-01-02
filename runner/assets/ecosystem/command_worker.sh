#!/bin/sh
set -eu

# Language-independent POSIX command worker for Commitkin's unified runner.
# Runs inside an isolated disposable container (no credentials, no host FS access).

ACTION="${COMMITKIN_ACTION:-run_suite}"
WORK_ROOT="${COMMITKIN_WORK_ROOT:-/work}"
STAGED_DIR="${COMMITKIN_STAGED_DIR:-/staged}"
ARTIFACTS_DIR="${COMMITKIN_ARTIFACTS_DIR:-/artifacts}"
IN_DIR="${COMMITKIN_IN_DIR:-/in}"
OUT_DIR="${COMMITKIN_OUT_DIR:-/out}"

mkdir -p "$WORK_ROOT/workspace" "$OUT_DIR"

record_git_revisions() {
  scan_root="$1"
  out_file="$2"
  : > "$out_file"
  [ -d "$scan_root" ] || return 0
  find "$scan_root" -maxdepth 5 -name .git -type d 2>/dev/null | sort | while IFS= read -r gitdir; do
    repo_dir="$(dirname "$gitdir")"
    sha="$(git -C "$repo_dir" rev-parse HEAD 2>/dev/null || true)"
    url="$(git -C "$repo_dir" config --get remote.origin.url 2>/dev/null || true)"
    if [ -n "$sha" ]; then
      printf '%s\t%s\t%s\n' "$repo_dir" "$url" "$sha" >> "$out_file"
    fi
  done
}

if [ "$ACTION" = "build_producer" ]; then
  PROD_DIR="$WORK_ROOT/producer"
  rm -rf "$PROD_DIR"
  if [ -n "${COMMITKIN_PRODUCER_HOST_DIR:-}" ] && [ -d "$COMMITKIN_PRODUCER_HOST_DIR" ]; then
    cp -a "$COMMITKIN_PRODUCER_HOST_DIR" "$PROD_DIR"
  else
    mkdir -p "$PROD_DIR"
    git -C "$PROD_DIR" init -q
    case "$COMMITKIN_PRODUCER_REPO" in
      *://*|/*|git@*) REPO_URL="$COMMITKIN_PRODUCER_REPO" ;;
      *) REPO_URL="https://github.com/$COMMITKIN_PRODUCER_REPO.git" ;;
    esac
    git -C "$PROD_DIR" remote add origin "$REPO_URL"
    FETCH_REF="${COMMITKIN_PRODUCER_COMMIT:-${COMMITKIN_PRODUCER_REF:-HEAD}}"
    git -C "$PROD_DIR" fetch --depth=1 --no-tags origin "$FETCH_REF" || git -C "$PROD_DIR" fetch --no-tags origin "$FETCH_REF"
    git -C "$PROD_DIR" -c advice.detachedHead=false checkout --force FETCH_HEAD
  fi

  cd "$PROD_DIR"
  BUILD_EXIT=0
  if [ -s "$IN_DIR/build.sh" ]; then
    set +e
    sh -eu "$IN_DIR/build.sh"
    BUILD_EXIT=$?
    set -e
  fi
  printf '%s\n' "$BUILD_EXIT" > "$OUT_DIR/build_exit"
  printf '%s\n' "$PROD_DIR" > "$OUT_DIR/producer_dir"
  exit "$BUILD_EXIT"
fi

# Default action: run_suite
SOURCE_DIR="$WORK_ROOT/source"
PROD_DIR="$WORK_ROOT/producer"
rm -rf "$SOURCE_DIR" "$PROD_DIR"
mkdir -p "$SOURCE_DIR"
if [ -d "$STAGED_DIR" ]; then
  cp -a "$STAGED_DIR/." "$SOURCE_DIR/"
fi
if [ -d "$ARTIFACTS_DIR/producer" ]; then
  cp -a "$ARTIFACTS_DIR/producer" "$PROD_DIR"
elif [ -n "${COMMITKIN_PRODUCER_HOST_DIR:-}" ] && [ -d "$COMMITKIN_PRODUCER_HOST_DIR" ]; then
  cp -a "$COMMITKIN_PRODUCER_HOST_DIR" "$PROD_DIR"
fi

export COMMITKIN_SOURCE_DIR="$SOURCE_DIR"
export COMMITKIN_PRODUCER_DIR="$PROD_DIR"
export COMMITKIN_WORKSPACE="$WORK_ROOT/workspace"
export COMMITKIN_VERIFY_OUT="$OUT_DIR/verify.json"

cd "$SOURCE_DIR"
SUITE_EXIT=0
if [ -s "$IN_DIR/suite.sh" ]; then
  set +e
  sh -eu "$IN_DIR/suite.sh"
  SUITE_EXIT=$?
  set -e
fi
printf '%s\n' "$SUITE_EXIT" > "$OUT_DIR/suite_exit"

VERIFY_EXIT=0
if [ -s "$IN_DIR/verify.sh" ]; then
  cd "$SOURCE_DIR"
  set +e
  sh -eu "$IN_DIR/verify.sh"
  VERIFY_EXIT=$?
  set -e
  printf '%s\n' "$VERIFY_EXIT" > "$OUT_DIR/verify_exit"
fi

record_git_revisions "$WORK_ROOT" "$OUT_DIR/revisions.txt"

if [ "$VERIFY_EXIT" -ne 0 ]; then
  exit "$VERIFY_EXIT"
fi
exit "$SUITE_EXIT"
