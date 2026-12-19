#!/bin/sh
# Installs `space`, the command-line tool for Tream Spaces.
#
#   curl -fsSL https://raw.githubusercontent.com/tream-labs/spaces-cli/main/install.sh | sh
#
# Settings (environment variables):
#   SPACE_INSTALL_DIR   where to put the program (default: ~/.local/bin)
#   SPACE_VERSION       a release tag such as v0.1.7 (default: the latest release)
#   SPACE_DOWNLOAD_URL  fetch the release files from this folder URL instead of GitHub
set -eu

repo="tream-labs/spaces-cli"
dir="${SPACE_INSTALL_DIR:-$HOME/.local/bin}"
version="${SPACE_VERSION:-}"

fail() {
	echo "install: $*" >&2
	exit 1
}

case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "unsupported system $(uname -s); space runs on macOS and Linux" ;;
esac
case "$(uname -m)" in
	arm64 | aarch64) arch=arm64 ;;
	x86_64 | amd64) arch=amd64 ;;
	*) fail "unsupported processor $(uname -m)" ;;
esac
asset="space_${os}_${arch}"

command -v curl >/dev/null 2>&1 || fail "curl is needed to download space"

if [ -n "${SPACE_DOWNLOAD_URL:-}" ]; then
	base="${SPACE_DOWNLOAD_URL%/}"
elif [ -n "$version" ]; then
	base="https://github.com/$repo/releases/download/$version"
else
	base="https://github.com/$repo/releases/latest/download"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset${version:+ $version}"
curl -fsSL "$base/$asset" -o "$tmp/$asset" || fail "could not download $base/$asset"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt" || fail "could not download $base/checksums.txt"

want="$(awk -v name="$asset" '$2 == name || $2 == "*" name { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || fail "the release has no checksum for $asset"
if command -v sha256sum >/dev/null 2>&1; then
	got="$(sha256sum "$tmp/$asset" | awk '{ print $1 }')"
elif command -v shasum >/dev/null 2>&1; then
	got="$(shasum -a 256 "$tmp/$asset" | awk '{ print $1 }')"
else
	fail "sha256sum or shasum is needed to check the download"
fi
[ "$got" = "$want" ] || fail "$asset did not match its published checksum; nothing was installed"

mkdir -p "$dir"
chmod 755 "$tmp/$asset"
# Move within the target folder so that replacing a running copy is atomic.
cp "$tmp/$asset" "$dir/space.new"
mv -f "$dir/space.new" "$dir/space"

echo "Installed space $("$dir/space" version) to $dir/space"

case ":$PATH:" in
	*":$dir:"*) ;;
	*)
		echo
		echo "$dir is not on your PATH. Add this line to your shell profile (~/.zshrc or ~/.bashrc):"
		echo "  export PATH=\"$dir:\$PATH\""
		;;
esac

missing=""
command -v aws >/dev/null 2>&1 || missing="$missing
  - AWS CLI: https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html"
command -v session-manager-plugin >/dev/null 2>&1 || missing="$missing
  - Session Manager plugin for the AWS CLI: https://docs.aws.amazon.com/systems-manager/latest/userguide/session-manager-working-with-install-plugin.html"
command -v mutagen >/dev/null 2>&1 || missing="$missing
  - Mutagen (keeps your folder and the space in sync): https://mutagen.io/documentation/introduction/installation"
if [ -n "$missing" ]; then
	echo
	echo "space also needs these, which are not installed yet:$missing"
fi

echo
echo "Next: in your project folder, run \`space init\`, edit space.yaml, then \`space up\`."
