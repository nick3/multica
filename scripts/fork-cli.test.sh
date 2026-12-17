#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
scratch=$(mktemp -d)
trap 'find "$scratch" -depth -delete' EXIT
cd "$scratch"
mkdir server
touch LICENSE NOTICE README.md
cat > go <<'MOCK'
#!/usr/bin/env bash
set -eu
while [[ "$1" != -o ]]; do shift; done
printf '%s-%s' "$GOOS" "$GOARCH" > "$2"
MOCK
chmod +x go
PATH="$scratch:$PATH" STABLE=true GITHUB_SHA=0123456789abcdef GITHUB_REF_NAME=v1.2.3 bash "$root/scripts/fork-cli.sh"
cd dist/cli
sha256sum -c checksums.txt
test "$(wc -l < checksums.txt)" -eq 12
test "$(tar -xOzf multica-cli-1.2.3-darwin-arm64.tar.gz multica)" = darwin-arm64
test "$(unzip -p multica_windows_amd64.zip multica.exe)" = windows-amd64
