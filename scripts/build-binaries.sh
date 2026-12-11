#!/usr/bin/env bash
# Build the personal harness for the fork's six supported native platforms.
set -euo pipefail
cd "$(dirname "$0")/.."

platform=""
out="bin/releases"
while (($#)); do
    case "$1" in
        --platform|--out)
            if (($# < 2)); then printf 'Missing value for %s\n' "$1" >&2; exit 2; fi
            if [[ "$1" == --platform ]]; then platform="$2"; else out="$2"; fi
            shift 2
            ;;
        --help|-h)
            printf 'Usage: bash scripts/build-binaries.sh [--platform linux-x64|linux-arm64|darwin-x64|darwin-arm64|windows-x64|windows-arm64] [--out directory]\n'
            exit 0
            ;;
        *) printf 'Unknown option: %s\n' "$1" >&2; exit 2 ;;
    esac
done

platforms=(linux-x64 linux-arm64 darwin-x64 darwin-arm64 windows-x64 windows-arm64)
if [[ -n "$platform" ]]; then
    case "$platform" in
        linux-x64|linux-arm64|darwin-x64|darwin-arm64|windows-x64|windows-arm64) platforms=("$platform") ;;
        *) printf 'Unsupported platform: %s\n' "$platform" >&2; exit 2 ;;
    esac
fi
bash scripts/bootstrap-vendor.sh
mkdir -p "$out"
out="$(cd "$out" && pwd)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

# The linked harness version reaches the detailed version, the header, self-update,
# and PIG_VERSION_FORMAT=harness --version; plain --version remains Pi-facing.
ldflags='-s -w'
if [[ -n "${VERSION:-}" ]]; then
    version="${VERSION#v}"
    if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]]; then
        printf 'Invalid release VERSION: %s\n' "$VERSION" >&2
        exit 2
    fi
    ldflags+=" -X github.com/MichaelKinsy/PiG/internal/coding/pigversion.HarnessVersion=$version"
fi

write_checksum() {
    local archive_name="${1##*/}"
    if command -v sha256sum >/dev/null 2>&1; then
        (cd "$out" && sha256sum "$archive_name" > "$archive_name.sha256")
    else
        (cd "$out" && shasum -a 256 "$archive_name" > "$archive_name.sha256")
    fi
    printf '%s\n' "$1"
}

build_platform() {
    local platform="$1"
    local os="${platform%-*}"
    local arch="${platform##*-}"
    if [[ "$arch" == x64 ]]; then arch=amd64; fi
    local package="$stage/$platform/ompig-slim"
    local binary=ompig-slim
    local archive_extension=tar.gz
    if [[ "$os" == windows ]]; then
        binary+=.exe
        archive_extension=zip
    fi
    mkdir -p "$package"
    printf 'Building %s\n' "$platform"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "${GO:-go}" build -mod=vendor -trimpath -ldflags="$ldflags" -o "$package/$binary" ./cmd/ompig-slim
    cp README.md "$package/README.md"
    cp LICENSE NOTICE "$package/"
    while IFS= read -r -d '' license; do
        local target="$package/licenses/${license#vendor/}"
        mkdir -p "$(dirname "$target")"
        cp "$license" "$target"
    done < <(find vendor -type f \( -iname 'LICENSE*' -o -iname 'LICENCE*' -o -iname 'COPYING*' -o -iname 'COPYRIGHT*' -o -iname 'NOTICE*' -o -iname '*NOTICES*' -o -iname 'PATENTS*' \) -print0)
    # Canonical SPDX license names (MIT.txt, Unicode-3.0.txt, etc.) do not
    # match the basename scan above. Keep their complete texts and the
    # component-specific attribution metadata with every distribution.
    local pig_notices="$package/licenses/github.com/MichaelKinsy/PiG"
    mkdir -p "$pig_notices"
    cp -R vendor/github.com/MichaelKinsy/PiG/LICENSES "$pig_notices/"
    cp vendor/github.com/MichaelKinsy/PiG/REUSE.toml "$pig_notices/"
    cp vendor/github.com/MichaelKinsy/PiG/LICENSE "$package/PiG-LICENSE"
    cp vendor/github.com/MichaelKinsy/PiG/NOTICE "$package/PiG-NOTICE"
    local archive="$out/ompig-slim-$platform.$archive_extension"
    if [[ "$archive_extension" == zip ]]; then
        python3 - "$stage/$platform" "$archive" <<'PY'
import pathlib
import sys
import zipfile

root = pathlib.Path(sys.argv[1])
with zipfile.ZipFile(sys.argv[2], "w", compression=zipfile.ZIP_DEFLATED) as package:
    for path in sorted(root.rglob("*")):
        if path.is_file():
            package.write(path, path.relative_to(root).as_posix())
PY
    else
        tar -C "$stage/$platform" -czf "$archive" ompig-slim
    fi
    write_checksum "$archive"
    if [[ "$os" == linux ]]; then
        local worker=ompig-nightshift-worker
        local worker_package="$stage/$platform/$worker"
        mv "$package" "$worker_package"
        rm "$worker_package/$binary"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "${GO:-go}" build -mod=vendor -trimpath -ldflags="$ldflags" -o "$worker_package/$worker" "./cmd/$worker"
        archive="$out/$worker-$platform.tar.gz"
        tar -C "$stage/$platform" -czf "$archive" "$worker"
        write_checksum "$archive"
    fi
}

pids=()
for platform in "${platforms[@]}"; do
    build_platform "$platform" &
    pids+=("$!")
done
failed=0
for pid in "${pids[@]}"; do
    if ! wait "$pid"; then
        failed=1
    fi
done
if ((failed)); then
    printf 'One or more platform builds failed\n' >&2
    exit 1
fi
