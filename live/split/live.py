"""Hears what this Mac plays, splits it into stems, and hands the stems to Chordus.

stdin   one JSON object per line: {"delay": seconds}. The end of stdin ends the helper.
stdout  blocks of stems: "CHOR", int64 number of the first sample, uint32 stems,
        uint32 samples, then the stems one after the other as 32-bit floats, mono.
        The last stem is the whole mix.
stderr  JSON lines: {"hello": [stems], "origin": wall-clock ms of sample 0},
        {"status": {...}}, {"error": "..."}; anything else is for the log.
"""
import argparse
import collections
import json
import os
import signal
import struct
import sys
import threading
import time

HERE = os.path.dirname(os.path.realpath(__file__))
sys.path.insert(0, HERE)

import numpy as np

from stream import RATE, Splitter

say_lock = threading.Lock()


def say(**m):
    with say_lock:
        sys.stderr.write(json.dumps(m) + "\n")
        sys.stderr.flush()


def note(text):
    with say_lock:
        sys.stderr.write(text.replace("\n", " | ") + "\n")
        sys.stderr.flush()


def slip(x, by):
    """The same sound one sample shorter (by = -1) or longer (by = 1), without a click."""
    n = x.shape[1]
    w = np.linspace(0, 1, n + by, endpoint=True, dtype=np.float32)
    i = np.arange(n + by)
    return x[:, np.minimum(i, n - 1)] * (1 - w) + x[:, np.clip(i - by, 0, n - 1)] * w


class Ear:
    """Puts captured sound on a timeline that runs with the wall clock.

    The sound card has a crystal of its own, and macOS may deliver nothing at all while
    nothing plays. Sample n always stands for the moment origin + n / 44100.
    """

    def __init__(self, mix, clock=time.time):
        self.mix, self.clock = mix, clock
        self.lock = threading.Lock()
        self.origin = clock()
        self.rate, self.res = None, None
        self.last = 0.0
        self.seen = collections.deque()
        self.base = None
        self.heard = 0.0            # when there was sound last
        self.since = None           # since when buffers arrive
        self.slips = self.pads = 0

    def due(self, now):
        return (now - self.origin) * RATE

    def fresh(self):
        """The next sound comes from a new capture."""
        with self.lock:
            self.rate = self.base = self.since = None
            self.seen.clear()

    def push(self, x, rate):
        """x [2, n] as captured just now, at the device's rate."""
        now = self.clock()
        with self.lock:
            if rate != self.rate:
                self.rate, self.res = rate, None
                if rate != RATE:
                    import soxr
                    self.res = soxr.ResampleStream(rate, RATE, 2, dtype="float32", quality="HQ")
            if np.abs(x).max(initial=0) > 1e-5:
                self.heard = now
            if self.res is not None:
                x = self.res.resample_chunk(np.ascontiguousarray(x.T)).T
            if self.since is None or now - self.last > 0.5:     # a start, or sound after a pause
                self.pad(int(self.due(now)) - x.shape[1] - self.mix.end)
                self.since, self.base = now, None
                self.seen.clear()
            self.last = now
            ahead = self.mix.end + x.shape[1] - self.due(now)
            # How early sound can be here; everything later than that is jitter.
            self.seen.append((now, ahead))
            while now - self.seen[0][0] > 3:
                self.seen.popleft()
            best = max(a for _, a in self.seen)
            if self.base is None:
                if now - self.since > 2.5:
                    self.base, self.off, self.credit = best, 0.0, 0.0
            else:
                off = best - self.base
                if off > 0.05 * RATE:                            # a burst after a stall
                    x = x[:, min(x.shape[1], int(off)):]
                    self.seen.clear()
                    self.off = 0.0
                else:
                    self.off += (off - self.off) * 0.005         # over about two seconds
                    self.credit -= self.off * 0.0002             # gently: the loop is slow
                    if abs(self.credit) >= 1 and x.shape[1] > 64:
                        by = 1 if self.credit > 0 else -1
                        x = slip(x, by)
                        self.credit -= by
                        self.slips += 1
            self.mix.add(x)

    def pad(self, n):
        if n > 0:
            self.mix.add(np.zeros((2, n), np.float32))
            self.pads += n

    def pulse(self):
        """Keeps the timeline going while nothing arrives."""
        now = self.clock()
        with self.lock:
            if now - self.last > 0.25:
                self.pad(int(self.due(now) - 0.05 * RATE) - self.mix.end)


# ---- where the sound comes from ---------------------------------------------


class Tap(threading.Thread):
    """All sound of this Mac, through a Core Audio tap that keeps the Mac itself quiet."""

    def __init__(self, ear):
        super().__init__(daemon=True)
        self.ear, self.error, self.apps, self.hush = ear, "", [], False
        self.quiet = time.time()    # the last moment without a reason to worry
        self.quit = threading.Event()

    def run(self):
        try:
            import catap
            import objc
            from catap.bindings.tap_description import TapMuteBehavior
        except Exception as e:
            self.error = f"Capturing this Mac's sound needs macOS 14.2 or newer ({e})."
            return
        wait, patience = 0.5, 6
        while not self.quit.is_set():
            self.ear.fresh()
            s = None
            try:
                s = catap.record_system_audio(mute=TapMuteBehavior.MUTED_WHEN_TAPPED, on_buffer=self.take,
                                              max_pending_buffers=200)
                s.start()
                note("capture started")
                self.error, began = "", time.time()
                while not self.quit.wait(0.5):
                    if s.capture_failed:
                        note("the capture broke off, probably because the output device changed")
                        break
                    with objc.autorelease_pool():
                        self.look(catap)
                    if self.hush and time.time() - began > patience:
                        # A permission given after the start only counts for a new tap.
                        note("only silence so far; trying again")
                        patience = min(60, patience * 1.5)
                        break
                    wait = 0.5
            except Exception as e:
                self.error = f"macOS did not let Chordus listen: {type(e).__name__}: {e}"
                note(self.error)
            finally:
                for last in (False, True) if s is not None else ():
                    try:
                        s.close()       # a second time in case the first one was cut short
                    except Exception as e:
                        if not last:
                            note(f"capture ended: {type(e).__name__}: {e}")
            self.quit.wait(wait)
            wait = min(5, wait * 2)

    def take(self, b):
        x = np.frombuffer(b.data, np.float32 if b.format.is_float else np.int16).reshape(b.frame_count, -1).T
        if not b.format.is_float:
            x = x.astype(np.float32) / 32768
        if x.shape[0] == 1:
            x = np.repeat(x, 2, axis=0)
        self.ear.push(x[:2], b.format.sample_rate)

    def look(self, catap):
        """Which apps play, and whether macOS keeps their sound from us: without the
        permission a tap delivers nothing but zeros."""
        try:
            busy = [p for p in catap.list_audio_processes() if p.is_outputting and p.pid != os.getpid()]
        except Exception as e:
            note(f"list of apps: {e}")
            return
        self.apps = sorted({p.name for p in busy})[:4]
        now = time.time()
        if not busy or self.ear.heard:
            self.quiet = now
        self.hush = now - self.quiet > 4


class File(threading.Thread):
    """A WAV file at the speed of the clock, for tests. rate and drift mimic a sound card."""

    def __init__(self, ear, path, drift=0.0):
        super().__init__(daemon=True)
        self.ear, self.error, self.apps, self.hush = ear, "", ["test file"], False
        import wave
        w = wave.open(path)
        self.rate = w.getframerate()
        x = np.frombuffer(w.readframes(w.getnframes()), np.int16).reshape(-1, w.getnchannels()).T
        self.x = np.repeat(x, 2, axis=0) if len(x) == 1 else x
        self.drift, self.quit = drift, threading.Event()

    def run(self):
        t0, at, n = time.time(), 0, 512
        while not self.quit.is_set():
            t = t0 + (at + n) / (self.rate * (1 + self.drift))
            time.sleep(max(0, t - time.time()))
            i = np.arange(at, at + n) % self.x.shape[1]
            self.ear.push(self.x[:, i].astype(np.float32) / 32768, self.rate)
            at += n


# ---- what takes it apart ----------------------------------------------------


class Brain:
    """The stem model on the graphics chip."""

    name = "BS-RoFormer on the GPU"

    def __init__(self, folder):
        import mlx.core as mx
        import model
        self.mx = mx
        mx.set_cache_limit(1 << 30)
        note(f"mlx {mx.__version__}, {mx.default_device()}")
        self.m = model.Model(folder)
        self.stems = self.m.stems

    def __call__(self, x, a, b):
        y = self.m.split(self.mx.array(x), a, b)
        self.mx.eval(y)
        return np.array(y)


class Bands:
    """Stands in for the model in tests: every stem is a slice of the spectrum."""

    name = "test bands"

    def __init__(self, stems, cost):
        self.stems, self.cost = stems, cost

    def __call__(self, x, a, b):
        t = time.time()
        f = np.fft.rfft(x, axis=1)
        k = len(self.stems) + 1             # the last slice belongs to nobody
        edge = np.geomspace(60, 16000, k - 1) * x.shape[1] / RATE
        which = np.searchsorted(edge, np.arange(f.shape[1]))
        y = np.stack([np.fft.irfft(np.where(which == i, f, 0), n=x.shape[1], axis=1)[:, a:b] for i in range(k - 1)])
        time.sleep(max(0, self.cost - (time.time() - t)))
        return y.astype(np.float32)


# ---- the loop ---------------------------------------------------------------


class Pace:
    """How much sound to take per step. More delay lets the chip rest longer."""

    def __init__(self, look):
        self.look, self.cost, self.delay = look, 0.0, 5.0

    def learn(self, seconds):
        self.cost = seconds if not self.cost else max(seconds, self.cost * 0.9 + seconds * 0.1)

    def hop(self):
        room = self.delay - 2.0 - self.look - self.cost      # two seconds stay in the speakers
        easy, least = self.cost / 0.5, self.cost / 0.85
        return max(0.4, least, min(easy, room))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", default=os.path.join(HERE, "..", "model"))
    ap.add_argument("--delay", type=float, default=5.0)
    ap.add_argument("--window", type=float, default=6.0)
    ap.add_argument("--look", type=float, default=0.25)
    ap.add_argument("--file", help="split this WAV instead of the Mac's sound")
    ap.add_argument("--drift", type=float, default=0.0)
    ap.add_argument("--bands", type=float, help="no model, a test splitter that takes this many seconds")
    ap.add_argument("--bench", action="store_true", help="measure the model on this Mac and end")
    o = ap.parse_args()

    out = os.fdopen(os.dup(1), "wb", buffering=0)
    os.dup2(2, 1)                           # a stray print must not land between the stems
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    pace = Pace(o.look)
    pace.delay = o.delay

    def orders():
        for line in sys.stdin:
            try:
                pace.delay = float(json.loads(line).get("delay", pace.delay))
            except ValueError:
                pass
        os._exit(0)

    if not o.bench:
        threading.Thread(target=orders, daemon=True).start()

    if o.bands is not None:
        with open(os.path.join(o.model, "model.json")) as f:
            brain = Bands(json.load(f)["stems"], o.bands)
    else:
        try:
            brain = Brain(o.model)
        except Exception as e:
            say(error=f"The stem model did not load: {type(e).__name__}: {e}")
            sys.exit(1)
    sp = Splitter(brain, brain.stems, window=o.window, look=o.look)

    # Two rounds on noise: the first one also compiles.
    x = np.random.default_rng(1).normal(0, 0.1, (2, sp.window)).astype(np.float32)
    for i in range(6 if o.bench else 3):
        t = time.time()
        brain(x, sp.window - 3 * RATE // 512 * 512, sp.window - 512 * 40)
        t = time.time() - t
        note(f"one step takes {t * 1000:.0f} ms")
        if i:
            pace.learn(t)
    if o.bench:
        return
    ear = Ear(sp.mix)
    src = File(ear, o.file, o.drift) if o.file else Tap(ear)
    say(hello=brain.stems + ["mix"], origin=ear.origin * 1000)
    src.start()

    told, busy, late, steps = 0.0, 0.0, 0.0, 0
    began = time.time()

    def tell():
        state = {"state": "ready", "model": brain.name, "stepMs": round(pace.cost * 1000), "busy": round(busy, 2),
                 "latency": round(late, 2), "skipped": round(sp.skipped / RATE, 1), "hears": time.time() - ear.heard < 1.5,
                 "hush": src.hush, "apps": src.apps}
        if src.error:
            state.update(state="error", text=src.error)
        say(status=state)

    tell()
    while True:
        ear.pulse()
        hop = pace.hop()
        with ear.lock:
            go = sp.ready(int(hop * RATE))
        now = time.time()
        if now - told > 1:
            told = now
            tell()
            if steps and steps % 100 == 0:
                note(f"step {pace.cost * 1000:.0f} ms every {hop:.2f} s, clock slips {ear.slips}, pads {ear.pads}")
        if not go:
            time.sleep(0.01)
            continue
        t = time.time()
        first, y, dry = sp.step(ear.lock)
        cost = time.time() - t
        if sp.worked:
            pace.learn(cost)
        busy = busy * 0.8 + 0.2 * min(1, cost / max(hop, cost))
        late = max(late * 0.9, time.time() - ear.origin - first / RATE)
        steps += 1
        y = np.concatenate([y, dry[None]]).astype(np.float32)
        head = b"CHOR" + struct.pack("<qII", first, y.shape[0], y.shape[1])
        data = memoryview(head + y.tobytes())
        try:
            while data:
                data = data[out.write(data):]
        except (BrokenPipeError, OSError):
            os._exit(0)


if __name__ == "__main__":
    main()
