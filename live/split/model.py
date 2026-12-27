"""BS-RoFormer in MLX: one shared trunk, and a small mask head for every stem."""
import json
import os

import mlx.core as mx

N, HOP, HEADS = 2048, 512, 8            # every model here looks at the sound this way
STEPS = 3                               # a trunk is worked out in this many parts


def norm(x, g):
    return mx.fast.rms_norm(x, g, 1e-12)


class Net:
    """One model from a folder that convert.py wrote.

    trunk(spec) turns the spectrum of a whole window into features. mask(features, stems,
    t0, t1) says, for some of its stems and frames, what to multiply the spectrum with.
    """

    def __init__(self, folder, stems=None, dtype=mx.float16):
        with open(os.path.join(folder, "model.json")) as f:
            c = json.load(f)
        self.stems = list(stems or c["stems"])
        self.groups, self.depth, self.dtype = c["groups"], c.get("depth", 12), dtype
        load = lambda n: {k: v.astype(dtype) for k, v in mx.load(os.path.join(folder, n + ".safetensors")).items()}
        self.w, heads = {}, {s: {} for s in self.stems}
        for n in c.get("trunk", ["trunk-1", "trunk-2", "trunk-3"]):
            self.w.update(load(n))
        for s in self.stems:
            for n in c.get("heads", {}).get(s, [s]):
                heads[s].update(load(n))
        self.h = {k: mx.stack([heads[s][k] for s in self.stems]) for k in heads[self.stems[0]]}
        mx.eval(self.w, self.h)

    def _block(self, x, p):
        w = self.w
        B, L, D = x.shape
        y = norm(x, w[p + "n1"])
        q, k, v = mx.split((y @ w[p + "qkv"]).reshape(B, L, 3 * HEADS, 64).transpose(0, 2, 1, 3), 3, axis=1)
        q = mx.fast.rope(q, 64, traditional=True, base=10000, scale=1.0, offset=0)
        k = mx.fast.rope(k, 64, traditional=True, base=10000, scale=1.0, offset=0)
        o = mx.fast.scaled_dot_product_attention(q, k, v, scale=0.125)
        o = o * mx.sigmoid(y @ w[p + "gw"] + w[p + "gb"]).transpose(0, 2, 1)[..., None]
        x = x + o.transpose(0, 2, 1, 3).reshape(B, L, -1) @ w[p + "o"]
        y = norm(x, w[p + "n2"]) @ w[p + "a"] + w[p + "ab"]
        y = 0.5 * y * (1 + mx.erf(y.astype(mx.float32) * 0.70710678).astype(y.dtype))
        return x + (y @ w[p + "b"] + w[p + "bb"])

    def _enter(self, spec):
        """spec [2, frames, 1025] -> [bands, frames, width]"""
        T = spec.shape[1]
        # for every frequency, left re/im then right re/im
        f = mx.stack([spec.real, spec.imag], axis=-1).transpose(1, 2, 0, 3).reshape(T, 1025, 4)
        w, bands, at = self.w, [], 0
        for n, (i, j, width) in enumerate(self.groups):
            c = j - i
            y = f[:, at:at + c * width].reshape(T, c, width * 4).transpose(1, 0, 2)
            y = y / mx.maximum(mx.sqrt(mx.sum(y * y, axis=-1, keepdims=True)), 1e-12) * (width * 4) ** 0.5
            y = y.astype(self.dtype) * w[f"s{n}.g"][:, None]
            bands.append(y @ w[f"s{n}.w"] + w[f"s{n}.b"][:, None])
            at += c * width
        return mx.concatenate(bands, axis=0)

    def trunk(self, spec, tick=lambda: None):
        """The features of a whole window. It is worked out in STEPS parts, and tick() is
        called after each of them; it may raise to give up."""
        x = self._once("enter", self._enter)(spec)
        for n in range(STEPS):
            def part(x, a=self.depth * n // STEPS, b=self.depth * (n + 1) // STEPS):
                for l in range(a, b):
                    x = self._block(x, f"l{l}.t.")
                    x = self._block(x.transpose(1, 0, 2), f"l{l}.f.").transpose(1, 0, 2)
                return norm(x, self.w["norm"]) if b == self.depth else x
            x = self._once(n, part)(x)
            mx.eval(x)
            tick()
        return x

    def _once(self, key, f):
        """f, compiled the first time."""
        c = self.__dict__.setdefault("made", {})
        if key not in c:
            c[key] = mx.compile(f)
        return c[key]

    def mask(self, x, stems, t0, t1):
        """-> complex [stems, 2, t1 - t0, 1025]."""
        pick = mx.array([self.stems.index(s) for s in stems])
        x, S, h, masks = x[:, t0:t1], len(stems), self.h, []
        for n, (i, j, width) in enumerate(self.groups):
            w1, b1, w2, b2 = (h[f"m{n}.{k}"][pick] for k in ("w1", "b1", "w2", "b2"))
            y = mx.tanh(x[i:j][None] @ w1 + b1[:, :, None])
            y = y @ w2 + b2[:, :, None]
            u, g = mx.split(y, 2, axis=-1)
            u = (u * mx.sigmoid(g)).astype(mx.float32)                  # S c T width*4
            masks.append(u.transpose(0, 2, 1, 3).reshape(S, t1 - t0, (j - i) * width, 2, 2))
        m = mx.concatenate(masks, axis=2)
        return (m[..., 0] + 1j * m[..., 1]).transpose(0, 3, 1, 2)


WIN = 0.5 - 0.5 * mx.cos(2 * mx.pi * mx.arange(N) / N)


def stft(audio):
    """audio [..., samples], a multiple of HOP long -> complex [..., frames, 1025]."""
    p = N // 2
    a = mx.concatenate([audio[..., 1:p + 1][..., ::-1], audio, audio[..., -p - 1:-1][..., ::-1]], axis=-1)
    T = audio.shape[-1] // HOP + 1
    return mx.fft.rfft(a[..., mx.arange(T)[:, None] * HOP + mx.arange(N)[None]] * WIN, axis=-1)


def istft(S, t0, a, b):
    """S [..., frames, 1025], its first frame being number t0 -> samples a..b of the sound."""
    t = S.shape[-2]
    y = mx.fft.irfft(S, n=N, axis=-1) * WIN
    y = y.reshape(*S.shape[:-1], 4, HOP)                                # overlap-add, four hops per frame
    w2 = (WIN * WIN).reshape(4, HOP)
    out, den = mx.zeros((*S.shape[:-2], t + 3, HOP)), mx.zeros((t + 3, HOP))
    for k in range(4):
        out = out.at[..., k:k + t, :].add(y[..., k, :])
        den = den.at[k:k + t].add(mx.broadcast_to(w2[k], (t, HOP)))
    out = (out / mx.maximum(den, 1e-8)).reshape(*S.shape[:-2], -1)
    i = N // 2 - t0 * HOP
    return out[..., a + i:b + i]
