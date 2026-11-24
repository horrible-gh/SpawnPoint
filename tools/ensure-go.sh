#!/bin/sh
# Print the path of a compatible Go executable. Download only when needed.
set -eu
repo_root=${1:?repository root is required}
cd "$repo_root"
required=$(awk '$1 == "go" { print $2; exit }' go.mod)
# Compare stable release versions numerically, including an optional patch.
version_at_least() {
  awk -v actual="$1" -v required="$2" 'BEGIN {
    if (actual !~ /^[0-9]+\.[0-9]+(\.[0-9]+)?$/ || required !~ /^[0-9]+\.[0-9]+(\.[0-9]+)?$/) exit 1
    split(actual, a, /[.]/); split(required, r, /[.]/)
    for (i = 1; i <= 3; i++) {
      if (a[i]+0 > r[i]+0) exit 0
      if (a[i]+0 < r[i]+0) exit 1
    }
    exit 0
  }'
}
if ! version_at_least "$required" "$required"; then
  echo '[build] Cannot read the required Go version from go.mod.' >&2
  exit 1
fi

go_usable() {
  [ -n "$1" ] && [ -x "$1" ] || return 1
  installed_version=$(env -u GOROOT GOTOOLCHAIN=local "$1" version 2>/dev/null) || return 1
  installed_version=$(printf '%s\n' "$installed_version" | awk '$1 == "go" && $2 == "version" && $3 ~ /^go/ { print substr($3,3); exit }')
  version_at_least "$installed_version" "$required"
}
# Existing system/user installations are preferred, even outside PATH.
for candidate in "$(command -v go || true)" /usr/local/go/bin/go /usr/lib/go/bin/go "${HOME:-/nonexistent}/.local/go/bin/go"; do
  [ -n "$candidate" ] || continue
  case "$candidate" in /*) ;; *) candidate="$repo_root/$candidate" ;; esac
  if go_usable "$candidate"; then
    printf '%s\n' "$candidate"
    exit 0
  fi
done

# Official Go 1.26 patch release; checksums from https://go.dev/dl/.
release=1.26.11
if ! version_at_least "$release" "$required"; then
  echo "[build] The bundled Go download version is below $required. Update the pinned toolchain or install a compatible Go release." >&2
  exit 1
fi
if [ "$(uname -s)" != Linux ]; then
  echo "[build] Automatic Go installation supports Linux. Install Go $required or newer from https://go.dev/dl/." >&2
  exit 1
fi
case "$(uname -m)" in
  x86_64|amd64) arch=amd64; checksum=9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec ;;
  aarch64|arm64) arch=arm64; checksum=6c2f29b458b5add0835f18b776f69c8881a6d88428f1484a6da55755e620757e ;;
  *) echo '[build] Automatic Go installation supports Linux amd64/arm64 only.' >&2; exit 1 ;;
esac
cache="$repo_root/.tmp/toolchains"
target="$cache/go$release-linux-$arch"
if go_usable "$target/bin/go"; then
  printf '%s\n' "$target/bin/go"
  exit 0
fi
if [ -e "$target" ]; then
  echo "[build] Incomplete or unusable toolchain at $target. Move it aside and retry." >&2
  exit 1
fi
for utility in tar sha256sum mktemp; do
  command -v "$utility" >/dev/null 2>&1 || { echo "[build] Missing $utility; cannot install Go." >&2; exit 1; }
done
if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
  echo '[build] Install curl or wget to download Go.' >&2
  exit 1
fi
umask 077
mkdir -p "$cache"
stage=$(mktemp -d "$cache/.install.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT
trap 'exit 1' HUP INT TERM
archive="$stage/go.tar.gz"
url="https://go.dev/dl/go$release.linux-$arch.tar.gz"
echo "[build] Downloading Go $release for Linux $arch..." >&2
if command -v curl >/dev/null 2>&1; then
  if ! curl --fail --show-error --location --retry 2 --connect-timeout 15 --max-time 300 --proto '=https' --proto-redir '=https' --output "$archive" "$url" >&2; then
    echo '[build] Go download failed. Check HTTPS access to go.dev and dl.google.com.' >&2
    exit 1
  fi
else
  if ! wget --https-only --timeout=30 --tries=3 -O "$archive" "$url" >&2; then
    echo '[build] Go download failed. Check HTTPS access to go.dev and dl.google.com.' >&2
    exit 1
  fi
fi
if ! printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c - >&2; then
  echo '[build] Go archive checksum verification failed; nothing installed.' >&2
  exit 1
fi
tar -xzf "$archive" -C "$stage"
if ! go_usable "$stage/go/bin/go"; then
  echo '[build] The verified Go archive does not contain a compatible executable.' >&2
  exit 1
fi
# Linux rename is atomic; never publish a partially extracted installation.
if ! mv -T -- "$stage/go" "$target" 2>/dev/null; then
  if ! go_usable "$target/bin/go"; then
    echo "[build] Could not publish Go at $target." >&2
    exit 1
  fi
fi
echo "[build] Go installed at $target" >&2
printf '%s\n' "$target/bin/go"
