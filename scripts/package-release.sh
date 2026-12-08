#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
tag="${1:-}"
if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Usage: bash scripts/package-release.sh vX.Y.Z" >&2
    exit 2
fi

editor_version=$(node -p 'require("./editors/vscode/package.json").version')
if [[ "$tag" != "v$editor_version" ]]; then
    echo "VS Code extension version $editor_version does not match $tag." >&2
    exit 1
fi

mkdir -p dist
dist="$PWD/dist"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

for os in linux darwin windows; do
    for arch in amd64 arm64; do
        bundle="quartz_${tag}_${os}_${arch}"
        mkdir "$stage/$bundle"
        binary="quartz"
        if [[ "$os" == "windows" ]]; then
            binary="quartz.exe"
        fi
        GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
            -ldflags "-s -w -X main.version=$tag" -o "$stage/$bundle/$binary" .
        cp LICENSE README.md "$stage/$bundle"
        if [[ "$os" == "windows" ]]; then
            (cd "$stage" && zip -q -r "$dist/$bundle.zip" "$bundle")
        else
            tar -C "$stage" -czf "$dist/$bundle.tar.gz" "$bundle"
        fi
    done
done

npm --prefix editors/vscode run package -- --out "$dist/quartz-vscode-$tag.vsix"
(
    cd "$dist"
    sha256sum quartz_"$tag"_*.tar.gz quartz_"$tag"_*.zip "quartz-vscode-$tag.vsix" > "quartz-$tag-sha256.txt"
)
