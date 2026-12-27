"""Takes a window of music apart, one model after the other, each on what the ones before left.

The voices go first. Drums and bass come out of what is left then, and everything else out
of what is left after that: the fewer other sounds are in the way, the cleaner a stem gets.
"""
import os

import mlx.core as mx
import numpy as np

from model import HOP, STEPS, Net, istft, stft
from pieces import CORE, MORE, PARTS, PIECES

SCALE = {"lead-vocal": 0.5, "toms": 0.5}    # these two come out of the 53-stem model too loud
KIT = PARTS["drums"] + ["percussion"]
REST = ["guitar"] + PARTS["guitar"] + ["keys"] + PARTS["keys"] + [s for s in MORE if s not in ("keys", "percussion")]
SPREAD = 6              # frames either side that decide together
BLOCK = 32              # frames are worked out in blocks, so the same shapes come back


class Late(Exception):
    """The chip is too busy to finish this in time."""


class Bands:
    """Sums over 62 bands and a few frames, for decisions that should not flicker."""

    def __init__(self, groups):
        widths = [w for i, j, w in groups for _ in range(j - i)]
        edges = np.cumsum([0] + widths)
        self.to = mx.array((np.repeat(np.arange(62), widths)[:, None] == np.arange(62)).astype(np.float32))
        # from one value per band to one per frequency, without steps between the bands
        self.back = mx.array(np.stack([np.interp(np.arange(1025), (edges[:-1] + edges[1:] - 1) / 2, row)
                                       for row in np.eye(62)], 1).astype(np.float32))

    def near(self, x, spread=SPREAD):
        """[..., frames, 1025] -> the sum over every band and the frames nearby, [..., frames, 62]."""
        t = mx.arange(x.shape[-2])
        return (mx.abs(t[:, None] - t[None]) <= spread).astype(mx.float32) @ (x @ self.to)

    def power(self, s, spread=SPREAD):
        return self.near(mx.sum(s.real * s.real + s.imag * s.imag, axis=-3), spread)

    def take(self, c, left):
        """What of stem c [2, frames, 1025] is really there in what is left."""
        hit = self.near(mx.sum(c.real * left.real + c.imag * left.imag, axis=0))
        return c * (mx.clip((hit / (self.power(c) + 1e-9) - 0.05) / 0.35, 0, 1) @ self.to.T)


    def beside(self, c, other):
        """Stem c without what is only a faint copy of the other one, 9 to 15 dB below it."""
        ratio = self.power(c, 20) / (self.power(other, 20) + 1e-9)
        return c * (mx.clip((ratio - 0.03) / 0.09, 0, 1) @ self.to.T)


class Chain:
    """chain(window [2, n], a, b, level) -> the pieces between samples a and b, one channel
    each, or None if go_on(share of the work done) said no along the way."""

    def __init__(self, folder):
        part = lambda n: Net(os.path.join(folder, n)) if os.path.exists(os.path.join(folder, n, "model.json")) else None
        self.all, self.voice, self.lead = Net(folder), part("vocals"), part("lead")
        self.bands = Bands(self.all.groups)
        # Name, window, look ahead, work. A model's run over 12 s is about 2.3 times one over 6 s.
        self.levels = [("good", 12.0, 1.5, 4.6), ("quick", 6.0, 0.3, 1.0)]
        if self.voice:
            self.levels.insert(0, ("best", 12.0, 2.0, 9.2))
        self.runs = {"best": 4, "good": 2, "quick": 1}      # of a model, per step
        self.wide = None        # how the pieces lie between left and right

    def __call__(self, x, a, b, level, go_on=lambda part: True):
        T = x.shape[1] // HOP + 1
        t0 = max(0, a // HOP - 3 - SPREAD) // BLOCK * BLOCK
        t1 = min(T, -(-(b // HOP + 4 + SPREAD) // BLOCK) * BLOCK)
        steps, done = self.runs[level] * STEPS, 0

        def tick():
            nonlocal done
            done += 1
            if done < steps and not go_on(done / steps):
                raise Late

        try:
            y = getattr(self, level)(x, t0, t1, tick)
        except Late:
            return None
        wide = mx.zeros((3, len(PIECES), 62)) if self.wide is None else self.wide
        s, self.wide = self._pieces(stft(x)[:, t0:t1], y, wide)
        y = istft(s, t0, a, b)
        mx.eval(y, self.wide)
        return y

    # ---- the levels: from a window to the spectra of the stems, frames t0..t1

    def _hear(self, net, x, whole, some, t0, t1, tick):
        """One model on sound x. Of `whole` stems it gives the sound of the whole window, of
        `some` the spectra of frames t0..t1."""
        s = stft(x)
        f = net.trunk(s, tick)
        n = x.shape[1]
        y = [istft(s * net.mask(f, [k], 0, s.shape[1])[0], 0, 0, n) for k in whole]
        z = dict(zip(some, s[None, :, t0:t1] * net.mask(f, some, t0, t1))) if some else {}
        if net is self.all:
            z.update({k: z[k] * v for k, v in SCALE.items() if k in z})
        mx.eval(y, z)
        return y, z

    def quick(self, x, t0, t1, tick):
        return self._hear(self.all, x, [], self.all.stems, t0, t1, tick)[1]

    def good(self, x, t0, t1, tick):
        (v, d, b), y = self._hear(self.all, x, ["vocal", "drums", "bass"], ["vocal", "drums", "bass"] + PARTS["vocal"] + KIT, t0, t1, tick)
        y.update(self._hear(self.all, x - v - d - b, [], REST, t0, t1, tick)[1])
        return y

    def best(self, x, t0, t1, tick):
        (v,), y = self._hear(self.voice, x, ["vocal"], ["vocal"], t0, t1, tick)
        (d, b), z = self._hear(self.all, x - v, ["drums", "bass"], ["drums", "bass"] + KIT, t0, t1, tick)
        y.update(z)
        y.update(self._hear(self.all, x - v - d - b, [], REST, t0, t1, tick)[1])
        # Who sings lead is told better from the whole music than from the voices alone.
        y.update(self._hear(self.lead or self.all, x, [], ["lead-vocal"], t0, t1, tick)[1])
        y["back-vocal"] = self.bands.beside(y["vocal"] - y["lead-vocal"], y["lead-vocal"])
        return y

    # ---- from stems that overlap to pieces that do not

    def _pieces(self, mix, y, wide):
        return self.all._once(tuple(sorted(y)), self._share)(mix, y, wide)

    def _share(self, mix, y, wide):
        """mix [2, frames, 1025] and the stems -> the pieces in one channel, [pieces, frames, 1025]."""
        take, out, left = self.bands.take, {}, mix
        for s in CORE:
            out[s] = y[s]
            left = left - out[s]
        # The drums claim shakers and congas too. Those come out of them again.
        kit = out["drums"] + left
        out["percussion"] = take(y["percussion"], kit)
        out["drums"] = take(out["drums"], kit - out["percussion"])
        left = kit - out["percussion"] - out["drums"]
        for s in MORE:
            if s not in out:
                out[s] = take(y[s], left)
                left = left - out[s]
        out["else"] = self._give_back(out, CORE + MORE, left)
        for s, parts in PARTS.items():
            for k in parts:
                out[k] = take(y[k], out[s])
                out[s] = out[s] - out[k]
            out[s] = self._give_back(out, parts, out[s])
        return self._fold(mx.stack([out[p] for p in PIECES]), wide)

    def _give_back(self, out, names, left):
        """What no stem claims goes to the stems that sound there, to each by its share. Only
        what is on its own stays over, and is returned."""
        own = mx.stack([self.bands.power(out[s]) for s in names])
        share = (own / (mx.sum(own, axis=0) + self.bands.power(left) + 1e-9)) @ self.bands.to.T
        for i, s in enumerate(names):
            out[s] = out[s] + left * share[i]
        return left * (1 - mx.sum(share, axis=0))

    def _fold(self, s, wide):
        """Left and right into the one channel a speaker has. Half of each would be too little
        for a sound that is wide, and nothing for one that is opposite on both sides. So every
        band of every piece is added up the way that keeps its loudness."""
        l, r, to = s[:, 0], s[:, 1], self.bands.to
        power = lambda v: mx.sum(v, axis=1) @ to
        wide = 0.6 * wide + mx.stack([power(l.real * l.real + l.imag * l.imag), power(r.real * r.real + r.imag * r.imag),
                                      power(l.real * r.real + l.imag * r.imag)])
        a, b, both = wide
        side = mx.clip((both / (mx.sqrt(a * b) + 1e-12) + 0.7) / 0.4, 0, 1) * 2 - 1        # -1: opposite
        gain = mx.clip(mx.sqrt((a + b) / 2 / ((a + side * side * b + 2 * side * both) / 4 + 1e-12)), 1, 2)
        back = self.bands.back.T
        return l * ((gain / 2) @ back)[:, None] + r * ((gain * side / 2) @ back)[:, None], wide
