"""The names of the pieces the music is taken apart into."""

PARTS = {"vocal": ["lead-vocal", "back-vocal"], "drums": ["kick", "snare", "hh", "toms"],
         "guitar": ["electric-guitar", "acoustic-guitar"], "keys": ["piano", "organ"]}
# Stems overlap: the model hears a synth bass as bass and as synth. The first four are
# taken as they are. Every other stem, in this order, takes from the rest what is there.
CORE = ["vocal", "drums", "bass", "guitar"]
MORE = ["keys", "bowed_strings", "brass", "saxophone", "woodwind", "percussion", "synth"]
# A stem with parts stands for what it has beside them. Together the pieces are the music.
PIECES = [p for s in CORE + MORE for p in [s] + PARTS.get(s, [])] + ["else"]
