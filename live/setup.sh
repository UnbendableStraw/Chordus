#!/bin/bash
# Gets the Python that Live mode runs on, into this folder. The release script puts it into the app.
# Downloads about 100 MB. Needs Apple silicon and macOS 14.2 or newer.
# Safe to run again: a finished part is skipped, and nothing outside this folder changes.
set -euo pipefail
cd "$(dirname "$0")"

PY_URL="https://github.com/astral-sh/python-build-standalone/releases/download/20261215/cpython-3.13.18%2B20261215-aarch64-apple-darwin-install_only_stripped.tar.gz"
PY_SHA=d48c41b0e03bb060c3a87e18b00e4b1947671fb0286fa6c9066e1637f40c82c8

if [ "$(uname -sm)" != "Darwin arm64" ]; then
	echo "Live mode needs a Mac with Apple silicon. Everything else in Chordus works without it." >&2
	exit 1
fi

fetch() { # url, file, sha256
	echo "$3  download/$2" | shasum -a 256 -c - >/dev/null 2>&1 && return
	curl -fL --retry 3 -C - -o "download/$2" "$1" || { rm -f "download/$2"; curl -fL --retry 3 -o "download/$2" "$1"; }
	if ! echo "$3  download/$2" | shasum -a 256 -c - >/dev/null; then
		rm -f "download/$2"
		echo "$2 did not arrive intact. Run this again." >&2
		exit 1
	fi
}

mkdir -p download

if [ ! -x python/bin/python3 ]; then
	echo "Python and its packages"
	fetch "$PY_URL" python.tar.gz "$PY_SHA"
	rm -rf python.new && mkdir python.new
	tar xzf download/python.tar.gz -C python.new --strip-components 1
	python.new/bin/python3 -I -m pip install --quiet --disable-pip-version-check --no-deps \
		--only-binary :all: --require-hashes -r requirements.txt
	rm -rf python && mv python.new python
fi

rm -rf download
echo "Python is ready in live/python."
