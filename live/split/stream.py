"""Turn endless sound into endless pieces, a window at a time.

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
    """Cuts windows, has them taken apart, and joins the results with a short crossfade.

    split(window [2, n], a, b) returns the pieces of that part, [pieces, b - a]. The window
    and how far to look ahead may change from step to step.
    """

    def __init__(self, split, pieces, window=12.0, look=1.5, fade=0.1):
        self.split, self.pieces = split, pieces
        self.fade = frames(fade)
        self.mix = Mix(window + 14)
        self.set(window, look)
        self.done = 0           # pieces are out up to this sample
        self.tail = None        # what the last window said about the next few samples
        self.skipped = 0
        self.worked = False     # whether the last step needed the model
        w = np.sin(np.linspace(0, np.pi / 2, self.fade, endpoint=False, dtype=np.float32)) ** 2
        self.rise = w

    def set(self, window, look):
        self.window, self.look = frames(window), max(frames(look), self.fade)

    def ready(self, hop):
        return self.mix.end - self.done >= hop + self.look

    def step(self, lock=contextlib.nullcontext(), oldest=None):
        """One window. Returns (number of the first sample, pieces [pieces, n]), or None in
        place of the pieces if split gave up.

        What is older than `oldest` seconds would come too late to be played and is left
        out. The lock is held only while the sound is copied."""
        most = self.window - self.look - frames(2.0)     # some past for the first sample too
        with lock:
            now = self.mix.end // HOP * HOP
            first = now - min(frames(oldest) if oldest else self.mix.size, self.mix.size - self.window)
            if self.done < first:                        # far behind: leave a hole, catch up
                self.skipped += first - self.done
                self.done, self.tail = first, None
            end = min(now, self.done + most + self.look)
            x = self.mix.get(end - self.window, end)
        upto, start = end - self.look, end - self.window
        a = self.done
        n = upto - a
        self.worked = np.abs(x).max() > 1e-5
        if self.worked:
            y = self.split(x, a - start, a - start + n + self.fade)
            if y is None:           # given up; the same stretch comes again
                return a, None
        else:
            y = np.zeros((len(self.pieces), n + self.fade), np.float32)
        if self.tail is not None:
            k = min(self.fade, n)
            y[:, :k] = y[:, :k] * self.rise[:k] + self.tail[:, :k] * (1 - self.rise[:k])
        self.tail = y[:, n:].copy()
        self.done = upto
        return a, y[:, :n]
