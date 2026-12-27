#!/usr/bin/env bash
# release.sh <version> — cross-compile release archives into dist/
# e.g. ./release.sh 0.1.0  →  dist/raidcal_0.1.0_linux_amd64.tar.gz etc.
set -euo pipefail
cd "$(dirname "$0")"

V="${1:?usage: ./release.sh <version>  (e.g. 0.1.0)}"
OUT="dist/raidcal_${V}"
PYTHON_BIN="${PYTHON_BIN:-}"

if [ -z "$PYTHON_BIN" ]; then
  for candidate in python3 python; do
    if command -v "$candidate" >/dev/null 2>&1; then
      PYTHON_BIN="$candidate"
      break
    fi
  done
fi
if [ -z "$PYTHON_BIN" ]; then
  echo "error: python3 (or python) is required for deterministic release archives" >&2
  exit 1
fi

targets=(
  "linux amd64 raidcal tar.gz"
  "linux arm64 raidcal tar.gz"
  "windows amd64 raidcal.exe zip"
)

rm -rf "$OUT"
mkdir -p "$OUT"

for t in "${targets[@]}"; do
  read -r goos goarch bin ext <<<"$t"
  dir="${OUT}/raidcal_${V}_${goos}_${goarch}"
  archive="${OUT}/raidcal_${V}_${goos}_${goarch}.${ext}"
  mkdir -p "$dir"
  echo ">> ${goos}/${goarch}"
  GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 \
    go build -trimpath -ldflags="-s -w" -o "$dir/$bin" ./cmd/raidcal
  chmod 0755 "$dir/$bin"
  cp LICENSE INSTALL.md README.md README.de.md config.example.yaml "$dir/"
  mkdir -p "$dir/packaging/systemd"
  cp packaging/systemd/raidcal.service "$dir/packaging/systemd/"
  "$PYTHON_BIN" packaging/mkarchive.py "$dir" "$archive" "$ext" "$bin"
  rm -rf "$dir"
done

echo "==> dist/:"
ls -la "$OUT"
