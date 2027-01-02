#!/bin/sh
set -eu

install_commitkin() (
  case $(uname -s) in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) echo "Unsupported operating system: $(uname -s)" >&2; exit 1 ;;
  esac
  case $(uname -m) in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
  esac

  releases=https://github.com/commitkin/commitkin/releases
  fetch() { curl --proto '=https' --proto-redir '=https' --retry 3 --retry-connrefused --connect-timeout 10 --max-time 60 -fsSL "$@"; }
  tag=${COMMITKIN_INSTALL_VERSION:-}
  if [ -z "$tag" ]; then
    latest=$(fetch -o /dev/null -w '%{url_effective}' "$releases/latest")
    tag=${latest#"$releases/tag/"}
    if [ "$latest" = "$tag" ]; then tag=; fi
  fi
  case "$tag" in *[!v0-9.]*) tag= ;; esac
  if ! printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'; then
    echo "Could not resolve a stable Commitkin release." >&2
    exit 1
  fi

  bin_dir=${COMMITKIN_INSTALL_DIR:-"$HOME/.local/bin"}
  mkdir -p "$bin_dir"
  bin_dir=$(cd "$bin_dir" && pwd)
  if [ -d "$bin_dir/commitkin" ]; then
    echo "$bin_dir/commitkin is a directory." >&2
    exit 1
  fi
  stage=$(mktemp -d "$bin_dir/.commitkin.XXXXXXXX")
  trap 'rm -rf "$stage"' EXIT
  trap 'exit 1' HUP INT TERM
  cd "$stage"
  asset=commitkin-$os-$arch
  fetch -o "$asset" "$releases/download/$tag/$asset"
  fetch -o checksums.txt "$releases/download/$tag/checksums.txt"
  awk -v asset="$asset" 'NF == 2 && $2 == asset { if (length($1) != 64 || $1 !~ /^[0-9a-f]+$/) invalid = 1; print; matches++ } END { exit invalid || matches != 1 }' checksums.txt > selected.sha256
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c selected.sha256
  else
    shasum -a 256 -c selected.sha256
  fi
  chmod 755 "$asset"
  mv -f "$asset" "$bin_dir/commitkin"
  printf 'Installed Commitkin %s to %s/commitkin\n' "$tag" "$bin_dir"
  case :$PATH: in
    *:"$bin_dir":*) ;;
    *) printf 'Add %s to your PATH.\n' "$bin_dir" ;;
  esac
)

install_commitkin
