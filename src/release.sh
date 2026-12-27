#!/bin/bash
# Puts together a signed Chordus.app that works from any folder, and a disk image of it.
#
#   src/release.sh <cliairplay> <python folder> <output folder>
#
# MODELS_URL       where the files in src/models.json are, for the download of the stem models
# SIGN_ID          Developer ID Application identity (default: the first one in the keychain).
#                  With SIGN_ID=- the app is only for the Mac it was built on
# NOTARY_PROFILE   name of a login saved with `xcrun notarytool store-credentials`. Without it
#                  nothing is sent to Apple, and other Macs will refuse to open the app.
set -euo pipefail
[ $# = 3 ] || { sed -n '2,11p' "$0"; exit 2; }
here="$(cd "$(dirname "$0")/.." && pwd)"
engine=$1 python=$2
mkdir -p "$3"
out=$(cd "$3" && pwd)
id=${SIGN_ID:-$(security find-identity -v -p codesigning | awk '/Developer ID Application/{print $2; exit}')}
[ -n "$id" ] || { echo "No Developer ID Application certificate found" >&2; exit 1; }
app="$out/Chordus.app"
[ ! -e "$app" ] || { echo "$app exists already" >&2; exit 1; }

mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/live"
cp "$here/app/Info.plist" "$app/Contents/Info.plist"
printf 'APPL????' > "$app/Contents/PkgInfo"
(cd "$here/src" && "${GO:-go}" build -trimpath -ldflags "-s -w -X main.modelsURL=${MODELS_URL:-}" -o "$app/Contents/MacOS/Chordus" .)
[ -n "${MODELS_URL:-}" ] || echo "MODELS_URL is not set: Live cannot download its stem models in this build"
cp "$engine" "$app/Contents/MacOS/cliairplay"
# The debug entries name the folders the engine was built in.
strip -S "$app/Contents/MacOS/cliairplay"
cp "$here/app/Chordus.icns" "$app/Contents/Resources/Chordus.icns"
cp -R "$python" "$app/Contents/Resources/live/python"
cp -R "$here/live/split" "$app/Contents/Resources/live/split"
cp -R "$here/src/engine-licence" "$app/Contents/Resources/licences"
cp "$here/LICENSE" "$here/src/GO-LICENSE.txt" "$app/Contents/Resources/licences/"
find "$app" -name __pycache__ -type d -prune -exec rm -rf {} +
find "$app" -name .DS_Store -delete
xattr -cr "$app"

# Every program and library gets its own signature, the inner ones first.
sign() {
  if [ "$id" = - ]; then codesign --force -s - "$@"; else codesign --force --options runtime --timestamp -s "$id" "$@"; fi
}
export id; export -f sign
find "$app/Contents/Resources" "$app/Contents/MacOS/cliairplay" -type f -print0 |
  xargs -0 file --no-dereference -N -00 | python3 -I -c '
import sys
f = sys.stdin.buffer.read().split(b"\0")
for name, kind in zip(f[::2], f[1::2]):
    if b"Mach-O" in kind and b"for architecture" not in name:
        sys.stdout.buffer.write(name + b"\0")' |
  xargs -0 -n 12 -P 1 bash -c 'sign "$@"' _
sign "$app"
codesign --verify --deep --strict "$app"

dmg="$out/Chordus.dmg"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp -R "$app" "$stage/"
ln -s /Applications "$stage/Applications"
hdiutil create -quiet -volname Chordus -srcfolder "$stage" -format UDZO "$dmg"
[ "$id" = - ] || codesign --timestamp -s "$id" "$dmg"

if [ -n "${NOTARY_PROFILE:-}" ]; then
  xcrun notarytool submit "$dmg" --keychain-profile "$NOTARY_PROFILE" --wait
  xcrun stapler staple "$dmg"
else
  echo "Not notarised: set NOTARY_PROFILE to send it to Apple"
fi
ls -lh "$dmg"
