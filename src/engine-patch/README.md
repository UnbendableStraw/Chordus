# Changes to the AirPlay engine

`chordus-engine.patch` applies to [cliairplay](https://github.com/music-assistant/airplay-cli) v0.5.34 (commit 30e4441f). Licence: GPL-3.0, like the engine.

What it adds:

- `--ahead <ms>`: load a buffered stream as far ahead of playback as the speaker takes, and keep the connection through long gaps in the answers
- `HOLD=1` before `ACTION=START`: load without playing. `START_UNIX_MS=<ms>` with `ACTION=RELEASE` then names the instant
- `[STATUS] loaded ms= ahead_ms= queued= held= answer_ms= late_us=` and `[STATUS] stream kind=`. `late_us` is how far the speaker's own crystal has drifted behind the wall clock
- With `--ptp-shared`, retry a slow answer from the clock service instead of opening a second clock
- On a busy network every clock message can be late for a while. That no longer counts as the speaker's clock stepping back, unless it lasts a minute or is more than half a second
- While loading ahead: send full packets (no `TCP_NODELAY`), keep the small send buffer, and drop what is still queued when the connection closes

Build on a Mac:

    git clone --recursive https://github.com/music-assistant/airplay-cli && cd airplay-cli
    git checkout 30e4441fcf5ccaf1f610289d59cf06c98600e62c && git submodule update --init --recursive
    patch -p1 < ../chordus-engine.patch
    make STATIC=1 VERSION=0.5.34-chordus4 OPENSSL=/path/to/openssl MACOSX_DEPLOYMENT_TARGET=13.0

`OPENSSL` is a folder with OpenSSL 3 as one library. The 1.1.1u that comes with libraop must not go into anything that is passed on: its licence does not go together with the GPL. To make the folder from the [3.5.10 release](https://github.com/openssl/openssl/releases/tag/openssl-3.5.10), run this in its source:

    ./Configure darwin64-arm64-cc no-shared no-tests no-apps no-docs no-module no-legacy no-engine no-quic no-zlib -mmacosx-version-min=13.0
    make build_libs
    mkdir -p /path/to/openssl && cp -R include /path/to/openssl/
    libtool -static -o /path/to/openssl/libopenssl.a libssl.a libcrypto.a

`if_ether.h` stands in for one header that zig lacks, for a cross-compile from Linux. It is not needed on a Mac.
