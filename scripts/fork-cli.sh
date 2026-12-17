#!/usr/bin/env bash
set -euo pipefail
version="0.0.0-g${GITHUB_SHA:0:12}"
if [[ "${STABLE:-}" == true ]]; then version="${GITHUB_REF_NAME#v}"; fi
out="$PWD/dist/cli"
mkdir -p "$out"
stage=$(mktemp -d)
trap 'find "$stage" -depth -delete' EXIT
cp LICENSE NOTICE README.md "$stage/"
flags="-s -w -X main.version=$version -X main.commit=${GITHUB_SHA:0:12} -X main.buildCommit=$GITHUB_SHA -X main.date=$(date -u +%FT%TZ)"
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    bin=multica
    ext=tar.gz
    if [[ "$os" == windows ]]; then bin=multica.exe; ext=zip; fi
    (cd server && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$flags" -o "$stage/$bin" ./cmd/multica)
    file="$out/multica-cli-$version-$os-$arch.$ext"
    if [[ "$os" == windows ]]; then
      (cd "$stage" && zip -q "$file" "$bin" LICENSE NOTICE README.md)
    else
      tar -czf "$file" -C "$stage" "$bin" LICENSE NOTICE README.md
    fi
    cp "$file" "$out/multica_${os}_$arch.$ext"
  done
done
(cd "$out" && sha256sum multica* > checksums.txt)
