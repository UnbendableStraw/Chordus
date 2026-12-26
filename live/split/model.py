"""BS-RoFormer in MLX: one shared trunk, and a small mask head for every stem."""
import json, os
import mlx.core as mx

N, HOP, HEADS = 2048, 512, 8

# Stems overlap: the model hears a synth bass as bass and as synth. Each stem in this
# order takes what the ones before it left over, so no sound plays twice. Then the parts
# share out their parent the same way.
ORDER = ["vocal", "drums", "bass", "guitar", "keys", "bowed_strings", "brass", "saxophone",
         "woodwind", "percussion", "synth"]
PARTS = {"vocal": ["lead-vocal", "back-vocal"], "drums": ["kick", "snare", "hh", "toms"],
         "guitar": ["electric-guitar", "acoustic-guitar"], "keys": ["piano", "organ"]}
SCALE = {"lead-vocal": 0.5, "toms": 0.5}    # these two come out of the model too loud
SPREAD = 6                                  # frames either side that decide together


def norm(x, g):
    return mx.fast.rms_norm(x, g, 1e-12)


class Model:
    def __init__(self, folder, stems=None, dtype=mx.float16):
        c = json.load(open(os.path.join(folder, "model.json")))
        self.stems = stems or c["stems"]
        self.groups = c["groups"]
        cast = lambda d: {k: v.astype(dtype) for k, v in d.items()}
        self.w = {}
        for n in (1, 2, 3):
            self.w.update(cast(mx.load(os.path.join(folder, f"trunk-{n}.safetensors"))))
        heads = [cast(mx.load(os.path.join(folder, s + ".safetensors"))) for s in self.stems]
        self.h = {k: mx.stack([h[k] for h in heads]) for k in heads[0]}
        self.dtype = dtype
        self.win = 0.5 - 0.5 * mx.cos(2 * mx.pi * mx.arange(N) / N)
        band = mx.concatenate([mx.full((w,), b) for b, w in enumerate(
            [w for i, j, w in self.groups for _ in range(j - i)])])
        self.bands = (band[:, None] == mx.arange(62)[None]).astype(mx.float32)     # 1025 x 62
        mx.eval(self.w, self.h, self.win, self.bands)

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

    def _run(self, audio, t0, t1):
        """audio [2, samples] float32. Returns [stems, 2, 1025, frames t0..t1) spectra."""
        pad = N // 2
        a = mx.concatenate([audio[:, 1:pad + 1][:, ::-1], audio, audio[:, -pad - 1:-1][:, ::-1]], axis=1)
        T = audio.shape[1] // HOP + 1
        idx = mx.arange(T)[:, None] * HOP + mx.arange(N)[None]
        spec = mx.fft.rfft(a[:, idx] * self.win, axis=-1)               # 2 T 1025
        # features: for every frequency, left re/im then right re/im
        f = mx.stack([spec.real, spec.imag], axis=-1).transpose(1, 2, 0, 3).reshape(T, 1025, 4)
        w, bands, at = self.w, [], 0
        for n, (i, j, width) in enumerate(self.groups):
            c = j - i
            y = f[:, at:at + c * width].reshape(T, c, width * 4).transpose(1, 0, 2)
            y = y / mx.maximum(mx.sqrt(mx.sum(y * y, axis=-1, keepdims=True)), 1e-12) * (width * 4) ** 0.5
            y = y.astype(self.dtype) * w[f"s{n}.g"][:, None]
            bands.append(y @ w[f"s{n}.w"] + w[f"s{n}.b"][:, None])
            at += c * width
        x = mx.concatenate(bands, axis=0)                               # bands T 256
        for l in range(12):
            x = self._block(x, f"l{l}.t.")
            x = self._block(x.transpose(1, 0, 2), f"l{l}.f.").transpose(1, 0, 2)
        x = norm(x, w["norm"])[:, t0:t1]
        S, h, masks = len(self.stems), self.h, []
        for n, (i, j, width) in enumerate(self.groups):
            y = mx.tanh(x[i:j][None] @ h[f"m{n}.w1"] + h[f"m{n}.b1"][:, :, None])
            y = y @ h[f"m{n}.w2"] + h[f"m{n}.b2"][:, :, None]
            u, g = mx.split(y, 2, axis=-1)
            u = (u * mx.sigmoid(g)).astype(mx.float32)                  # S c T width*4
            masks.append(u.transpose(0, 2, 1, 3).reshape(S, t1 - t0, (j - i) * width, 2, 2))
        m = mx.concatenate(masks, axis=2)
        m = m[..., 0] + 1j * m[..., 1]                                  # S T 1025 2
        whole = spec.transpose(1, 2, 0)[t0:t1]
        out = {s: whole * m[i] * SCALE.get(s, 1.0) for i, s in enumerate(self.stems)}
        self._share(whole, ORDER, out)
        for parent, parts in PARTS.items():
            if parent in out:
                self._share(out[parent], parts, out)
        return mx.stack([out[s] for s in self.stems])

    def _share(self, left, order, out):
        t = mx.arange(left.shape[0])
        near = (mx.abs(t[:, None] - t[None]) <= SPREAD).astype(mx.float32)
        for s in order:
            if s not in out:
                continue
            c = out[s]
            hit = mx.sum(c.real * left.real + c.imag * left.imag, axis=-1)
            own = mx.sum(c.real * c.real + c.imag * c.imag, axis=-1)
            g = (near @ (hit @ self.bands)) / (near @ (own @ self.bands) + 1e-9)
            g = mx.clip((g - 0.05) / 0.35, 0, 1) @ self.bands.T
            out[s] = c * g[..., None]
            left = left - out[s]

    def split(self, audio, s0, s1):
        """The stems between samples s0 and s1 (multiples of HOP), [stems, 2, s1-s0]."""
        T = audio.shape[1] // HOP + 1
        t0, t1 = max(0, s0 // HOP - 2 - SPREAD), min(T, s1 // HOP + 3 + SPREAD)
        S = self._compiled(audio.shape[1], t0, t1)(audio)
        y = mx.fft.irfft(S.transpose(0, 3, 1, 2), n=N, axis=-1) * self.win   # S 2 t N
        t = t1 - t0
        # overlap-add, four hops per frame
        y = y.reshape(*y.shape[:3], 4, HOP)
        w2 = (self.win * self.win).reshape(4, HOP)
        out, den = mx.zeros((y.shape[0], 2, t + 3, HOP)), mx.zeros((t + 3, HOP))
        for k in range(4):
            out = out.at[:, :, k:k + t].add(y[:, :, :, k])
            den = den.at[k:k + t].add(mx.broadcast_to(w2[k], (t, HOP)))
        out = (out / mx.maximum(den, 1e-8)).reshape(y.shape[0], 2, -1)
        a = s0 + N // 2 - t0 * HOP
        return out[:, :, a:a + s1 - s0]

    def _compiled(self, n, t0, t1):
        c = self.__dict__.setdefault("cache", {})
        k = (n, t0, t1)
        if k not in c:
            c[k] = mx.compile(lambda a: self._run(a, t0, t1))
        return c[k]
