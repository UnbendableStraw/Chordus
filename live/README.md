# The live stem splitter

Chordus starts `split/live.py` with the Python in `python/`. It captures this Mac's sound, splits it on the graphics chip and hands the stems to Chordus.

`./setup.sh` fetches the two parts that are too big for git: `python/` and `model/`. It checks every download against a fixed checksum.

- `split/live.py`: capture, clock, pacing
- `split/stream.py`: cuts the sound into windows and joins the results
- `split/model.py`: the stem model in MLX, and how overlapping stems share the sound
- `split/convert.py`: cuts the original 53-stem checkpoint down to the stems in `model/`

Measure the speed on this Mac: `python/bin/python3 split/live.py --bench`

Credits: stem model by ZFTurbo and MVSep (MIT). MLX by Apple (MIT). catap by Sage Betko (MIT). PyObjC (MIT). NumPy (BSD). python-soxr with libsoxr (LGPL-2.1). Python (PSF licence), built by [python-build-standalone](https://github.com/astral-sh/python-build-standalone). Their licence texts arrive with them, in `python/lib/python3.13/`.
