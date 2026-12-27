# The live stem splitter

Chordus starts `split/live.py` with a Python of its own. It captures this Mac's sound, splits it on the graphics chip and hands the pieces to Chordus.

`./setup.sh` fetches that Python into `python/`, and checks the downloads against fixed checksums. The release script puts it into the app.

- `split/live.py`: capture, clock, and how thoroughly to split
- `split/stream.py`: cuts the sound into windows and joins the results
- `split/chain.py`: the models one after the other, and how overlapping stems share the sound
- `split/model.py`: a BS-RoFormer in MLX
- `split/pieces.py`: the names of the pieces
- `split/convert.py`: turns an original checkpoint into the files `model.py` reads

Measure the speed on this Mac, once Chordus has downloaded the models: `python/bin/python3 split/live.py --model ~/Library/Application\ Support/Chordus/model --bench`

The models are in `Library/Application Support/Chordus/model` in your home folder. That folder holds the 53-stem model, its folder `vocals/` the one for voices and `lead/` the one that tells lead from backing. The last two can be removed: Chordus then splits the good way instead of the best.

Credits:

- 53-stem model by ZFTurbo and MVSep (MIT): https://github.com/ZFTurbo/Music-Source-Separation-Training/releases/tag/v1.0.21
- Voices: `bs_roformer_ft1_anvuew_sdr_12.55.ckpt` by anvuew (GPL-3.0): https://huggingface.co/anvuew/BS-RoFormer
- Lead vocal: `karaoke_bs_roformer_anvuew.ckpt` by anvuew (GPL-3.0): https://huggingface.co/anvuew/karaoke_bs_roformer
- Changes to the models: converted to half precision and sorted into other files, the first one also cut down to 21 stems
- MLX by Apple (MIT). catap by Sage Betko (MIT). PyObjC (MIT). NumPy (BSD). python-soxr with libsoxr (LGPL-2.1). Python (PSF licence). Their licence texts are in `python/lib/python3.13/`, the GPL-3.0 is in `../LICENSE`
