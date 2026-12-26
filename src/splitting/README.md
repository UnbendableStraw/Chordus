# How the first song was split

Chordus was made to sing "Cara Mia Addio" from Portal 2 with a room full of HomePods. These scripts split that one recording into 14 parts, by the notes each voice sings and where it stands between left and right. The times and notes in them fit only that song, so take them as an example rather than a tool. The recording and the stems belong to Valve and are not included.

They ran in this order, in one working folder:

1. `prep.py` lifts out the lead. Needs `cara.wav` (the song) and `sep/vox_bs.wav` (its vocals, from a BS-RoFormer model)
2. `secA.py`, `secB.py`, `secC1.py`, `secC2.py` split the three sections with `ntf.py`. `secC1.py` also needs the drums from Demucs (`htdemucs_ft`), in `sep/dm/`
3. `build.py` joins the sections and writes the show

Make the folder `st/` first. Needs Python with NumPy, SciPy, PyTorch, soundfile and matplotlib. For any other song, use a stem splitter you like and press **New show from stems**.
