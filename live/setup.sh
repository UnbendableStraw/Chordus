#!/bin/bash
# Gets what Live mode needs, into this folder: a Python of its own and the stem model.
# Downloads about 1.6 GB, keeps about 800 MB. Needs Apple silicon and macOS 14.2 or newer.
# Safe to run again: finished parts are skipped, and nothing outside this folder changes.
set -euo pipefail
cd "$(dirname "$0")"

PY_URL="https://github.com/astral-sh/python-build-standalone/releases/download/20261215/cpython-3.13.18%2B20261215-aarch64-apple-darwin-install_only_stripped.tar.gz"
PY_SHA=d48c41b0e03bb060c3a87e18b00e4b1947671fb0286fa6c9066e1637f40c82c8
CKPT_URL="https://github.com/ZFTurbo/Music-Source-Separation-Training/releases/download/v1.0.21/mvsep_mega_model_bs_roformer_53_stems_v1.ckpt"
CKPT_SHA=c62820893bbf86d4e734f966bd142d9157cfc8bb8e79e9d8f9ea553f3ff3519f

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
	echo "1/2  Python and its packages"
	fetch "$PY_URL" python.tar.gz "$PY_SHA"
	rm -rf python.new && mkdir python.new
	tar xzf download/python.tar.gz -C python.new --strip-components 1
	python.new/bin/python3 -I -m pip install --quiet --disable-pip-version-check --no-deps \
		--only-binary :all: --require-hashes -r requirements.txt
	rm -rf python && mv python.new python
fi

if [ ! -f model/model.json ]; then
	echo "2/2  Stem model (1.4 GB)"
	fetch "$CKPT_URL" stems53.ckpt "$CKPT_SHA"
	# PyTorch is only needed to read the original file, so it goes when that is done.
	rm -rf download/torch model.new && mkdir model.new
	python/bin/python3 -I -m pip install --quiet --disable-pip-version-check --only-binary :all: \
		--target download/torch "torch==2.16.0" "safetensors==0.8.0"
	PYTHONPATH=download/torch python/bin/python3 -B split/convert.py download/stems53.ckpt model.new
	rm -rf model && mv model.new model
fi

rm -rf download
echo "Live mode is ready. Quit Chordus and open it again."
