"""Hears what this Mac plays, takes it apart, and hands the pieces to Chordus.

stdin   one JSON object per line: {"delay": seconds}. The end of stdin ends the helper.
stdout  blocks of pieces: "CHOR", int64 number of the first sample, uint32 pieces,
        uint32 samples, then the pieces one after the other as 32-bit floats, mono.
        Together the pieces are the whole music.
stderr  JSON lines: {"hello": [pieces], "origin": wall-clock ms of sample 0},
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

from stream import RATE, Splitter, frames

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
        looked = 0.0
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
                    if time.time() - looked >= 1.9:     # asking macOS takes a while
                        looked = time.time()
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


class Level:
    """One way of splitting: how long a window, how far ahead, how much work against the
    other levels, and the seconds a step takes on this Mac."""

    def __init__(self, name, window, look, work, cost=1.0):
        self.name, self.window, self.look, self.work, self.cost = name, window, look, work, cost


class Brain:
    """The chain of stem models on the graphics chip."""

    name = "BS-RoFormer on the GPU"
    levels = ()                 # the best one first

    def __init__(self, folder):
        import mlx.core as mx
        import chain
        self.mx = mx
        mx.set_cache_limit(2 << 30)
        note(f"mlx {mx.__version__}, {mx.default_device()}")
        self.chain = chain.Chain(folder)
        self.pieces = chain.PIECES
        self.levels = [Level(*v) for v in self.chain.levels]

    def __call__(self, x, a, b, level, go_on=lambda part: True):
        y = self.chain(self.mx.array(x), a, b, level.name, go_on)
        return None if y is None else np.array(y)

    def lose(self, level, why):
        """Does without a level that does not work here. The lightest one has to."""
        if level is self.levels[-1]:
            raise why
        note(f"{level.name} splitting does not work here: {type(why).__name__}: {why}")
        self.levels.remove(level)


class Bands(Brain):
    """Stands in for the models in tests: every piece is a slice of the spectrum."""

    name = "test bands"

    def __init__(self, folder, cost):
        import pieces
        self.pieces = pieces.PIECES
        self.levels = [Level("best", 12.0, 2.0, 9, cost * 9), Level("good", 12.0, 1.5, 4.5, cost * 4.5), Level("quick", 6.0, 0.3, 1, cost)]
        self.slow = 1.0             # a test can make the chip busy

    def __call__(self, x, a, b, level, go_on=lambda part: True):
        t = time.time()
        f = np.fft.rfft(x.mean(axis=0))
        k = len(self.pieces)
        edge = np.geomspace(60, 16000, k - 1) * x.shape[1] / RATE
        which = np.searchsorted(edge, np.arange(len(f)))
        y = np.stack([np.fft.irfft(np.where(which == i, f, 0), n=x.shape[1])[a:b] for i in range(k)])
        spent = time.time() - t
        for i in range(1, 13):
            time.sleep(max(0, level.cost * self.slow - spent) / 12)
            if i < 12 and not go_on(i / 12):
                return None
        return y.astype(np.float32)


# ---- the loop ---------------------------------------------------------------


class Pace:
    """Which level to work at, and how much music to take per step.

    A step has to be done before the next one is due, and what it finds has to reach the
    speakers in time. What remains of the delay waits in the speakers and carries them
    over trouble with the Wi-Fi.
    """

    KEEP = 2.0          # seconds of the delay the speakers get in any case
    LAST = 1.1          # and what they can do with for once

    def __init__(self, levels, delay):
        self.levels, self.delay = levels, delay         # the best level comes first
        self.slow = 1.0                                 # the chip now, against when it was measured
        self.at, self.fine = 0, None
        self.patience, self.rose = 12.0, None

    def cost(self, level):
        return level.cost * self.slow

    def learn(self, level, seconds):
        now = seconds / level.cost
        self.slow = max(now, self.slow * 0.85 + now * 0.15)

    def spare(self, level):
        """Time a heavier level leaves for splitting the same music the quick way, should the
        chip turn out to be busy halfway."""
        quick = self.levels[-1]
        return 0 if level is quick else 2 * self.cost(quick)

    def need(self, level):
        """The shortest delay a level can work with, the way the chip runs now."""
        c = self.cost(level)
        return self.KEEP + self.spare(level) + level.look + c + c / 0.8

    def usual(self, level):
        """The same when nothing else keeps the chip busy."""
        now, self.slow = self.slow, min(1.0, self.slow)
        need, self.slow = self.need(level), now
        return need

    def hop(self, level):
        c = self.cost(level)
        room = self.delay - self.KEEP - self.spare(level) - level.look - c
        wifi = min(3.0, max(0.0, (self.delay - 7) / 3))
        return max(0.4, c / 0.8, min(c / 0.6, room - wifi, level.window - level.look - 2.5))

    def drop(self, slow):
        """A step was given up: on with the lightest level."""
        self.slow, self.at, self.fine = slow, len(self.levels) - 1, None

    def choose(self, now):
        """Down to a lighter level at once, up again when there has been room for a while.
        If that was too early, it takes longer the next time."""
        fits = [i for i, v in enumerate(self.levels) if self.need(v) <= self.delay]
        want = fits[0] if fits else len(self.levels) - 1
        if self.rose is not None and now - self.rose > 60:
            self.patience, self.rose = 12.0, None
        if want >= self.at:
            if want > self.at and self.rose is not None:
                self.patience, self.rose = min(180.0, self.patience * 3), None
            self.at, self.fine = want, None
        elif self.fine is None:
            self.fine = now
        elif now - self.fine > self.patience:
            self.at, self.fine, self.rose = want, None, now
        return self.levels[self.at]


def measure(brain, pace, rounds):
    """How long a step takes at every level, tried out on noise. Without a number of rounds
    only the lightest level is measured and the best one that has a chance, for a quick start."""
    noise = np.random.default_rng(1).normal(0, 0.1, (2, RATE * 13)).astype(np.float32)

    def run(v, n):
        w, look = frames(v.window), frames(v.look)
        for i in range(n):
            t = time.time()
            brain(noise[:, :w], w - look - frames(min(4.0, v.window / 2)), w - look, v)
            v.cost = time.time() - t        # the first round also gets the chip ready
            note(f"{v.name}: a step takes {v.cost * 1000:.0f} ms" + ("" if i else ", the first time"))

    def guess(by):
        for v in brain.levels[:-1]:
            v.cost = by.cost * v.work / by.work

    quick = brain.levels[-1]
    run(quick, rounds or 2)
    guess(quick)
    for v in brain.levels[:-1]:
        if rounds or pace.need(v) < 20:
            try:
                run(v, rounds or 2)
            except Exception as e:
                brain.lose(v, e)
                continue
            if not rounds:
                guess(v)
                break
    for v in brain.levels:
        note(f"{v.name} splitting needs {pace.need(v):.1f} s of delay")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", default=os.path.join(HERE, "..", "model"))
    ap.add_argument("--delay", type=float, default=12.0)
    ap.add_argument("--file", help="split this WAV instead of the Mac's sound")
    ap.add_argument("--drift", type=float, default=0.0)
    ap.add_argument("--bands", type=float, help="no models, a test splitter that takes this many seconds")
    ap.add_argument("--bench", action="store_true", help="measure the models on this Mac and end")
    o = ap.parse_args()

    out = os.fdopen(os.dup(1), "wb", buffering=0)
    os.dup2(2, 1)                           # a stray print must not land between the pieces
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    orders = {"delay": o.delay}

    def listen():
        for line in sys.stdin:
            try:
                m = json.loads(line)
                orders["delay"] = float(m.get("delay", orders["delay"]))
                if "busy" in m and o.bands is not None:
                    brain.slow = float(m["busy"])
            except ValueError:
                pass
        os._exit(0)

    if not o.bench:
        threading.Thread(target=listen, daemon=True).start()

    try:
        brain = Bands(o.model, o.bands) if o.bands is not None else Brain(o.model)
    except Exception as e:
        say(error=f"The stem models did not load: {type(e).__name__}: {e}")
        sys.exit(1)
    pace = Pace(brain.levels, o.delay)

    measure(brain, pace, 3 if o.bench else 0)
    if o.bench:
        return
    level = pace.choose(time.time())
    began = 0.0

    def go_on(part):
        """Asked between the models of a step, of which `part` is done. If the chip has got so
        busy that the rest would come too late, the same music is split the quick way."""
        spent = time.time() - began
        slow = spent / part / level.cost
        late = ear.origin + sp.done / RATE + pace.delay - pace.LAST - 2 * brain.levels[-1].cost * slow
        if level is brain.levels[-1] or part < 0.2 or began + spent / part <= late:
            return True
        pace.drop(slow)
        return False

    sp = Splitter(lambda x, a, b: brain(x, a, b, level, go_on), brain.pieces, max(v.window for v in brain.levels), level.look)
    ear = Ear(sp.mix)
    src = File(ear, o.file, o.drift) if o.file else Tap(ear)
    say(hello=brain.pieces, origin=ear.origin * 1000)
    src.start()

    told, busy, late, steps, hop, moved = 0.0, 0.0, 0.0, 0, 1.0, 0.0

    def tell():
        state = {"state": "ready", "model": brain.name, "level": level.name, "busy": round(busy, 2),
                 "need": round(pace.need(brain.levels[-1]), 1), "best": round(pace.usual(brain.levels[0]), 1),
                 "stepMs": round(pace.cost(level) * 1000), "latency": round(late, 2),
                 "skipped": round(sp.skipped / RATE, 1), "hears": time.time() - ear.heard < 1.5,
                 "hush": src.hush, "apps": src.apps}
        if src.error:
            state.update(state="error", text=src.error)
        say(status=state)

    tell()
    while True:
        ear.pulse()
        now = time.time()
        if pace.delay != orders["delay"]:
            pace.delay, moved = orders["delay"], now
        was, level = level, pace.choose(now)
        if was is not level:
            note(f"{level.name} splitting now: a step takes {pace.cost(level) * 1000:.0f} ms, the delay is {pace.delay:g} s")
        sp.set(level.window, level.look)
        hop = pace.hop(level)
        with ear.lock:
            go = sp.ready(int(hop * RATE))
        if now - told > 1:
            told = now
            tell()
        if not go:
            time.sleep(0.01)
            continue
        began, skipped = time.time(), sp.skipped
        try:
            first, y = sp.step(ear.lock, pace.delay - 1)
        except Exception as e:
            brain.lose(level, e)
            pace.drop(pace.slow)
            continue
        cost = time.time() - began
        if began - moved < 10:
            sp.skipped = skipped        # the speakers start again after a new delay and miss nothing
        if y is None:
            note(f"the chip is busy: {cost:.1f} s for part of a {level.name} step")
            continue
        if sp.worked:
            pace.learn(level, cost)
        busy = busy * 0.6 + 0.4 * min(1, cost / max(hop, cost))
        late = max(late * 0.9, time.time() - ear.origin - first / RATE)
        steps += 1
        if steps % 60 == 0:
            note(f"{level.name}: {pace.cost(level) * 1000:.0f} ms every {hop:.1f} s, clock slips {ear.slips}, pads {ear.pads}")
        y = y.astype(np.float32, copy=False)
        data = memoryview(b"CHOR" + struct.pack("<qII", first, y.shape[0], y.shape[1]) + y.tobytes())
        try:
            while data:
                data = data[out.write(data):]
        except (BrokenPipeError, OSError):
            os._exit(0)


if __name__ == "__main__":
    main()
