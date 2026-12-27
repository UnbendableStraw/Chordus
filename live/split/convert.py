"""Turns a BS-RoFormer checkpoint into the files model.py reads, in half precision.

usage: convert.py model.ckpt out-dir stem[,stem...] [all stems of the checkpoint, in order]
"""
import json
import os
import re
import sys

import numpy as np
import torch
from safetensors.numpy import save_file

MOST = 22 << 20         # no file bigger than this

src, dst, use = sys.argv[1], sys.argv[2], sys.argv[3].split(",")
names = sys.argv[4].split(",") if len(sys.argv) > 4 else use
sd = torch.load(src, map_location="cpu", weights_only=True)
sd = sd.get("state_dict", sd)
g = lambda k: sd[k].to(torch.float16).numpy()
depth = 1 + max(int(m[1]) for m in (re.match(r"layers\.(\d+)\.", k) for k in sd) if m)
bands = [sd[f"band_split.to_features.{b}.1.weight"].shape[1] // 4
         for b in range(sum(re.fullmatch(r"band_split\.to_features\.\d+\.1\.weight", k) is not None for k in sd))]
assert sum(bands) == 1025, bands
out = {}
for l in range(depth):
    for a, ax in enumerate("tf"):
        p, q = f"layers.{l}.{a}.layers.0.", f"l{l}.{ax}."
        out[q + "n1"] = g(p + "0.norm.gamma")
        out[q + "qkv"] = g(p + "0.to_qkv.weight").T
        out[q + "gw"], out[q + "gb"] = g(p + "0.to_gates.weight").T, g(p + "0.to_gates.bias")
        out[q + "o"] = g(p + "0.to_out.0.weight").T
        out[q + "n2"] = g(p + "1.net.0.gamma")
        out[q + "a"], out[q + "ab"] = g(p + "1.net.1.weight").T, g(p + "1.net.1.bias")
        out[q + "b"], out[q + "bb"] = g(p + "1.net.4.weight").T, g(p + "1.net.4.bias")
out["norm"] = g("final_norm.gamma")
groups, i = [], 0               # bands of the same width run as one batch
while i < len(bands):
    j = i
    while j < len(bands) and bands[j] == bands[i]:
        j += 1
    groups.append((i, j, bands[i]))
    i = j
for n, (i, j, w) in enumerate(groups):
    out[f"s{n}.g"] = np.stack([g(f"band_split.to_features.{b}.0.gamma") for b in range(i, j)])
    out[f"s{n}.w"] = np.stack([g(f"band_split.to_features.{b}.1.weight").T for b in range(i, j)])
    out[f"s{n}.b"] = np.stack([g(f"band_split.to_features.{b}.1.bias") for b in range(i, j)])


def write(name, arrays):
    parts, size = [{}], 0
    for k in sorted(arrays):
        v = np.ascontiguousarray(arrays[k])
        if parts[-1] and size + v.nbytes > MOST:
            parts.append({})
            size = 0
        parts[-1][k] = v
        size += v.nbytes
    files = [name] if len(parts) == 1 else [f"{name}-{n + 1}" for n in range(len(parts))]
    for f, p in zip(files, parts):
        save_file(p, os.path.join(dst, f + ".safetensors"))
    return files


os.makedirs(dst, exist_ok=True)
c = {"stems": use, "groups": groups, "depth": depth, "trunk": write("trunk", out), "heads": {}}
for s in use:
    m, out = names.index(s), {}
    for n, (i, j, w) in enumerate(groups):
        for k, r in (("1", "0.0"), ("2", "0.2")):
            out[f"m{n}.w{k}"] = np.stack([g(f"mask_estimators.{m}.to_freqs.{b}.{r}.weight").T for b in range(i, j)])
            out[f"m{n}.b{k}"] = np.stack([g(f"mask_estimators.{m}.to_freqs.{b}.{r}.bias") for b in range(i, j)])
    c["heads"][s] = write(s, out)
with open(os.path.join(dst, "model.json"), "w") as f:
    json.dump(c, f)
print(dst, len(bands), "bands,", depth, "layers,", ", ".join(use))
