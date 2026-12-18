#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")"
if [[ $# -lt 1 ]]; then
  echo "Usage: bash Linux/build-linux.sh /absolute/output/StudioReceiver-linux [version]" >&2
  exit 2
fi

out_bin="$1"
version="${2:-1.0.24-linux}"
out_dir="$(dirname -- "$out_bin")"
out_name="$(basename -- "$out_bin")"
mkdir -p -- "$out_dir"

export PATH="/Applications/Docker.app/Contents/Resources/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
image="final-fusion-linux-builder:ubuntu26.04"

if ! docker image inspect "$image" >/dev/null 2>&1; then
  docker build --platform linux/amd64 -t "$image" -f Dockerfile.build .
fi

docker run --rm --platform linux/amd64 \
  -v "$(pwd):/src" \
  -v "$out_dir:/out" \
  -w /src \
  "$image" \
  bash -c "set -euo pipefail
    go mod tidy
    go test -v ./...
    go build -trimpath -ldflags='-s -w -X main.releaseVersion=${version}' -o '/out/${out_name}' .
    chmod 755 '/out/${out_name}'
    '/out/${out_name}' --self-test
    ldd '/out/${out_name}' | head -n 30
  "
