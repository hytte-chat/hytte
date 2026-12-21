#!/bin/sh
# Install hytte from the GitHub releases.
#
#   curl -fsSL https://hyttechat.com/install.sh | sh
#
# Environment:
#   HYTTE_VERSION      a release tag such as v0.1.0 (default: the latest release)
#   HYTTE_INSTALL_DIR  where to put the binary (default: /usr/local/bin, or
#                      ~/.local/bin without root or sudo)
#
# The download is checked against the release's checksums.txt; if cosign is
# installed, checksums.txt's signature is verified too.
#   HYTTE_SKIP_VERIFY  set to 1 (or pass --skip-verify) to bypass cosign check
#                      when cosign is not installed (not recommended)
set -eu

# Everything runs from main(), called on the last line: if the download is
# cut off mid-way, the shell never runs a half-received script.
main() {

    SKIP_VERIFY=${HYTTE_SKIP_VERIFY:-0}
    for arg in "$@"; do
        case "$arg" in
            --skip-verify) SKIP_VERIFY=1 ;;
        esac
    done

    REPO="hytte-chat/hytte"

    say() { printf '%s\n' "$*"; }
    die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }
    have() { command -v "$1" >/dev/null 2>&1; }

    fetch() { # url dest
        if have curl; then curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1"
        elif have wget; then wget -q --https-only --secure-protocol=TLSv1_2 -O "$2" "$1"
        else die "needs curl or wget"
        fi
    }

    os=$(uname -s | tr '[:upper:]' '[:lower:]')
    case "$os" in
        linux|darwin|freebsd) ;;
        *) die "unsupported OS: $os (Windows: download the zip from https://github.com/$REPO/releases)" ;;
    esac
    case "$(uname -m)" in
        x86_64|amd64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        armv7l|armv7) arch=armv7 ;;
        *) die "unsupported CPU: $(uname -m)" ;;
    esac

    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT INT TERM

    version=${HYTTE_VERSION:-}
    if [ -z "$version" ]; then
        fetch "https://api.github.com/repos/$REPO/releases/latest" "$tmp/latest.json"
        version=$(sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' "$tmp/latest.json" | head -n 1)
        [ -n "$version" ] || die "couldn't find the latest release"
    fi
    case "$version" in v*) ;; *) version="v$version" ;; esac
    # Only a plain release tag: it ends up in URLs and the signer identity.
    printf '%s' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' ||
        die "not a release version: $version"

    archive="hytte_${version#v}_${os}_${arch}.tar.gz"
    base="https://github.com/$REPO/releases/download/$version"
    say "Downloading hytte $version for $os/$arch…"
    fetch "$base/$archive" "$tmp/$archive" || die "no download for $os/$arch in $version"
    fetch "$base/checksums.txt" "$tmp/checksums.txt"

    if have cosign; then
        fetch "$base/checksums.txt.sigstore.json" "$tmp/checksums.txt.sigstore.json"
        cosign verify-blob --bundle "$tmp/checksums.txt.sigstore.json" \
            --certificate-identity "https://github.com/$REPO/.github/workflows/release.yml@refs/tags/$version" \
            --certificate-oidc-issuer https://token.actions.githubusercontent.com \
            "$tmp/checksums.txt" >/dev/null 2>&1 || die "signature check of checksums.txt failed"
        say "Signature OK (cosign)."
    elif [ "$SKIP_VERIFY" = "1" ]; then
        say "WARNING: cosign not installed; skipping signature verification (--skip-verify)." >&2
    else
        die "cosign is required to verify the release signature (install cosign, or pass --skip-verify to bypass)"
    fi

    want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
    [ -n "$want" ] || die "$archive is not in checksums.txt"
    if have sha256sum; then got=$(sha256sum "$tmp/$archive" | awk '{ print $1 }')
    elif have shasum; then got=$(shasum -a 256 "$tmp/$archive" | awk '{ print $1 }')
    else die "needs sha256sum or shasum to check the download"
    fi
    [ "$want" = "$got" ] || die "checksum mismatch for $archive"
    say "Checksum OK."

    tar -xzf "$tmp/$archive" -C "$tmp" hytte

    dir=${HYTTE_INSTALL_DIR:-}
    sudo=""
    if [ -z "$dir" ]; then
        dir=/usr/local/bin
        if [ ! -w "$dir" ]; then
            if [ "$(id -u)" -ne 0 ] && have sudo; then
                sudo=sudo
            else
                dir="$HOME/.local/bin"
            fi
        fi
    fi
    $sudo mkdir -p "$dir"
    $sudo install -m 0755 "$tmp/hytte" "$dir/hytte"
    say "Installed $("$dir/hytte" -v) to $dir/hytte"
    case ":$PATH:" in
        *":$dir:"*) ;;
        *) say "Note: $dir is not in your PATH." ;;
    esac
    say ""
    say "Start it:            hytte"
    say "Public HTTPS URL:    hytte --tunnel"
    say "Create a user:       hytte -u NAME   (the first account is the admin)"
}

main "$@"
