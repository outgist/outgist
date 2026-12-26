#!/bin/sh
# Install outgist from GitHub Releases (Linux / macOS).
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/outgist/outgist/main/install.sh | sh
# Options via environment:
#   OUTGIST_REPO=owner/repo     (default: outgist/outgist)
#   OUTGIST_VERSION=v0.1.0      (default: latest release)
#   OUTGIST_INSTALL_DIR=/path   (default: /usr/local/bin, or ~/.local/bin if not writable)
set -eu

REPO="${OUTGIST_REPO:-outgist/outgist}"
VERSION="${OUTGIST_VERSION:-latest}"
INSTALL_DIR="${OUTGIST_INSTALL_DIR:-}"

need() {
	if ! command -v "$1" >/dev/null 2>&1; then
		echo "outgist install: required command not found: $1" >&2
		exit 1
	fi
}
need uname
need tar
need mkdir
if command -v curl >/dev/null 2>&1; then
	DOWNLOAD="curl -fsSL"
elif command -v wget >/dev/null 2>&1; then
	DOWNLOAD="wget -qO-"
else
	echo "outgist install: need curl or wget" >&2
	exit 1
fi

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
	linux) os=linux ;;
	darwin) os=darwin ;;
	*) echo "outgist install: unsupported OS: $os (use install.ps1 on Windows)" >&2; exit 1 ;;
esac

arch=$(uname -m)
case "$arch" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) echo "outgist install: unsupported architecture: $arch" >&2; exit 1 ;;
esac

tag="$VERSION"
base="https://github.com/${REPO}/releases/download/${VERSION}"

# goreleaser names assets outgist_<version>_<os>_<arch>.tar.gz using the tag without "v".
ver_no_v="${VERSION#v}"
asset="outgist_${ver_no_v}_${os}_${arch}.tar.gz"
if [ "$VERSION" = "latest" ]; then
	# Release assets are versioned, so resolve the latest tag from the redirect.
	final_url=""
	if command -v curl >/dev/null 2>&1; then
		final_url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest" 2>/dev/null || true)
	fi
	tag="${final_url##*/}"
	if [ -z "$tag" ] || [ "$tag" = "latest" ]; then
		echo "outgist install: could not resolve the latest release; set OUTGIST_VERSION (e.g. OUTGIST_VERSION=v0.1.0)" >&2
		exit 1
	fi
	ver_no_v="${tag#v}"
	asset="outgist_${ver_no_v}_${os}_${arch}.tar.gz"
	base="https://github.com/${REPO}/releases/download/${tag}"
fi

url="${base}/${asset}"
echo "outgist install: downloading ${url}"

tmpdir=$(mktemp -d 2>/dev/null || mktemp -d -t outgist)
trap 'rm -rf "$tmpdir"' EXIT
$DOWNLOAD "$url" > "${tmpdir}/${asset}" || {
	echo "outgist install: download failed (does release ${tag} have ${asset}?)" >&2
	exit 1
}

# Best-effort checksum verification.
if $DOWNLOAD "${base}/checksums.txt" > "${tmpdir}/checksums.txt" 2>/dev/null; then
	if command -v sha256sum >/dev/null 2>&1; then
		want=$(grep " ${asset}\$" "${tmpdir}/checksums.txt" | awk '{print $1}')
		got=$(sha256sum "${tmpdir}/${asset}" | awk '{print $1}')
	elif command -v shasum >/dev/null 2>&1; then
		want=$(grep " ${asset}\$" "${tmpdir}/checksums.txt" | awk '{print $1}')
		got=$(shasum -a 256 "${tmpdir}/${asset}" | awk '{print $1}')
	fi
	if [ -n "${want:-}" ] && [ "${want}" != "${got:-}" ]; then
		echo "outgist install: checksum mismatch for ${asset}" >&2
		exit 1
	fi
fi

tar -xzf "${tmpdir}/${asset}" -C "${tmpdir}"
bin=$(find "${tmpdir}" -maxdepth 2 -type f -name outgist | head -n 1)
if [ -z "$bin" ]; then
	echo "outgist install: outgist binary not found in archive" >&2
	exit 1
fi

if [ -z "$INSTALL_DIR" ]; then
	if [ -w /usr/local/bin ]; then
		INSTALL_DIR=/usr/local/bin
	else
		INSTALL_DIR="${HOME}/.local/bin"
	fi
fi
mkdir -p "$INSTALL_DIR"
install -m 0755 "$bin" "${INSTALL_DIR}/outgist" 2>/dev/null || {
	cp "$bin" "${INSTALL_DIR}/outgist"
	chmod 0755 "${INSTALL_DIR}/outgist"
}

echo "outgist install: installed to ${INSTALL_DIR}/outgist"
"${INSTALL_DIR}/outgist" --version
case ":${PATH}:" in
	*":${INSTALL_DIR}:"*) ;;
	*) echo "outgist install: add ${INSTALL_DIR} to your PATH to run 'outgist' directly." ;;
esac
