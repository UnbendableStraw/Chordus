"""Turn endless sound into endless stems, a window at a time.

Nothing here knows the clock, the Mac or the model, so it can be tested anywhere.
"""
import contextlib

import numpy as np

RATE, HOP = 44100, 512
frames = lambda seconds: int(round(seconds * RATE / HOP)) * HOP


class Mix:
    """The last seconds of sound, addressed by the sample's number since the start."""

    def __init__(self, seconds):
        self.size = frames(seconds)
        self.buf = np.zeros((2, self.size * 2), np.float32)
        self.end = 0            # number of the next sample

    def add(self, x):
        while x.shape[1]:
            at = self.end % self.size
            n = min(x.shape[1], self.size - at)
            self.buf[:, at:at + n] = self.buf[:, at + self.size:at + self.size + n] = x[:, :n]
            self.end += n
            x = x[:, n:]

    def get(self, a, b):
        """Samples a..b, silence where there is nothing (any more, or before the start)."""
        out = np.zeros((2, b - a), np.float32)
        lo, hi = max(a, 0, self.end - self.size), min(b, self.end)
        if hi > lo:
            at = lo % self.size
            out[:, lo - a:hi - a] = self.buf[:, at:at + hi - lo]
        return out


class Splitter:
    """Cuts windows, runs the model, and joins the pieces with a short crossfade.

    split(window [2, n], a, b) returns the stems [stems, 2, b - a] of that part.
    """

    def __init__(self, split, stems, window=8.0, look=0.5, fade=0.1):
        self.split, self.stems = split, stems
        self.window = frames(window)
        self.fade = frames(fade)
        self.look = max(frames(look), self.fade)
        self.mix = Mix(window + 12)
        self.done = 0           # stems are out up to this sample
        self.tail = None        # what the last window said about the next few samples
        self.skipped = 0
        self.worked = False     # whether the last step needed the model
        w = np.sin(np.linspace(0, np.pi / 2, self.fade, endpoint=False, dtype=np.float32)) ** 2
        self.rise = w

    def ready(self, hop):
        return self.mix.end - self.done >= hop + self.look

    def set_look(self, seconds):
        self.look = max(frames(seconds), self.fade)

    def step(self, lock=contextlib.nullcontext()):
        """One window. Returns (first sample number, mono stems [stems, n], mono mix [n]).
        The lock is held only while the sound is copied."""
        with lock:
            end = self.mix.end // HOP * HOP
            x = self.mix.get(end - self.window, end)
        upto, start = end - self.look, end - self.window
        most = self.window - self.look - frames(1.5)     # some past for the first sample too
        if upto - self.done > most:                      # far behind: leave a hole, catch up
            self.skipped += upto - most - self.done
            self.done, self.tail = upto - most, None
        a = self.done
        n = upto - a
        dry = x[:, a - start:a - start + n].mean(axis=0)
        self.worked = np.abs(x).max() > 1e-5
        if self.worked:
            y = np.asarray(self.split(x, a - start, a - start + n + self.fade)).mean(axis=1)
        else:
            y = np.zeros((len(self.stems), n + self.fade), np.float32)
        if self.tail is not None:
            k = min(self.fade, n)
            y[:, :k] = y[:, :k] * self.rise[:k] + self.tail[:, :k] * (1 - self.rise[:k])
        self.tail = y[:, n:].copy()
        self.done = upto
        return a, y[:, :n], dry
