"""Cut the 53-stem checkpoint down to the stems Chordus uses.

usage: convert.py mega53.ckpt out-dir
"""
import json, re, sys
import numpy as np, torch
from safetensors.numpy import save_file

ALL = ("accordion acoustic-guitar back-vocal banjo bass bassoon bells bowed_strings brass cello clarinet congas "
       "digital-piano dobro double-bass drums electric-guitar flute french-horn glockenspiel guitar harmonica harp "
       "harpsichord hh keys kick lead-vocal mandolin marimba oboe organ percussion piano saxophone sitar snare strings "
       "synth tambourine timpani toms triangle trombone trumpet tuba ukulele viola violin vocal wind wind-chimes woodwind").split()
BANDS = [2]*24 + [4]*12 + [12]*8 + [24]*8 + [48]*8 + [128, 129]
USE = sys.argv[3].split(",") if len(sys.argv) > 3 else (
    "vocal lead-vocal back-vocal drums kick snare hh toms percussion bass guitar acoustic-guitar electric-guitar "
    "keys piano organ synth bowed_strings brass saxophone woodwind".split())

sd = torch.load(sys.argv[1], map_location="cpu", weights_only=True)
sd = sd.get("state_dict", sd)
g = lambda k: sd[k].to(torch.float16).numpy()
out = {}
for l in range(12):
    for a, ax in enumerate("tf"):
        p, q = f"layers.{l}.{a}.layers.0.", f"l{l}.{ax}."
        out[q+"n1"] = g(p+"0.norm.gamma")
        out[q+"qkv"] = g(p+"0.to_qkv.weight").T
        out[q+"gw"], out[q+"gb"] = g(p+"0.to_gates.weight").T, g(p+"0.to_gates.bias")
        out[q+"o"] = g(p+"0.to_out.0.weight").T
        out[q+"n2"] = g(p+"1.net.0.gamma")
        out[q+"a"], out[q+"ab"] = g(p+"1.net.1.weight").T, g(p+"1.net.1.bias")
        out[q+"b"], out[q+"bb"] = g(p+"1.net.4.weight").T, g(p+"1.net.4.bias")
out["norm"] = g("final_norm.gamma")
# Bands of the same width run as one batch.
groups, i = [], 0
while i < len(BANDS):
    j = i
    while j < len(BANDS) and BANDS[j] == BANDS[i]: j += 1
    groups.append((i, j, BANDS[i])); i = j
for n, (i, j, w) in enumerate(groups):
    out[f"s{n}.g"] = np.stack([g(f"band_split.to_features.{b}.0.gamma") for b in range(i, j)])
    out[f"s{n}.w"] = np.stack([g(f"band_split.to_features.{b}.1.weight").T for b in range(i, j)])
    out[f"s{n}.b"] = np.stack([g(f"band_split.to_features.{b}.1.bias") for b in range(i, j)])
keys = sorted(out)
for n in range(3):          # three files, none too big to move around
    save_file({k: np.ascontiguousarray(out[k]) for k in keys[n::3]}, f"{sys.argv[2]}/trunk-{n+1}.safetensors")
for s in USE:
    m, out = ALL.index(s), {}
    for n, (i, j, w) in enumerate(groups):
        for k, r in (("1", "0.0"), ("2", "0.2")):
            out[f"m{n}.w{k}"] = np.stack([g(f"mask_estimators.{m}.to_freqs.{b}.{r}.weight").T for b in range(i, j)])
            out[f"m{n}.b{k}"] = np.stack([g(f"mask_estimators.{m}.to_freqs.{b}.{r}.bias") for b in range(i, j)])
    save_file({k: np.ascontiguousarray(v) for k, v in out.items()}, f"{sys.argv[2]}/{s}.safetensors")
json.dump({"stems": USE, "groups": groups}, open(sys.argv[2]+"/model.json", "w"))
print(len(USE), "stems")
