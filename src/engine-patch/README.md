# Changes to the AirPlay engine

`chordus-engine.patch` applies to [cliairplay](https://github.com/music-assistant/airplay-cli) v0.5.34 (commit 30e4441f). Licence: GPL-3.0, like the engine.

What it adds:

- `--ahead <ms>`: load a buffered stream as far ahead of playback as the speaker takes, and keep the connection through long gaps in the answers
- `HOLD=1` before `ACTION=START`: load without playing. `START_UNIX_MS=<ms>` with `ACTION=RELEASE` then names the instant
- `[STATUS] loaded ms= ahead_ms= queued= held= answer_ms= late_us=` and `[STATUS] stream kind=`. `late_us` is how far the speaker's own crystal has drifted behind the wall clock
- With `--ptp-shared`, retry a slow answer from the clock service instead of opening a second clock
- While loading ahead: send full packets (no `TCP_NODELAY`), keep the small send buffer, and drop what is still queued when the connection closes

Build on a Mac, in this folder:

    git clone --recursive https://github.com/music-assistant/airplay-cli && cd airplay-cli
    git checkout 30e4441fcf5ccaf1f610289d59cf06c98600e62c && git submodule update --init --recursive
    patch -p1 < ../chordus-engine.patch
    make STATIC=1 VERSION=0.5.34-chordus3
    cp bin/cliairplay-macos-arm64 ../../../Chordus.app/Contents/MacOS/cliairplay

Then run `src/build.sh`, which signs the app again.

The copy in Chordus.app was cross-compiled from Linux with zig 0.17.1. `if_ether.h` stands in for one header zig lacks and is not needed on a Mac.
