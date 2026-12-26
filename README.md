# Chordus

Plays the separate tracks of a song on separate AirPlay speakers, all starting on the same instant. In Live mode it splits whatever this Mac plays, a few seconds behind.

## Before the first run

1. Plug the Mac into Ethernet if you can. On Wi-Fi every voice crosses the air twice, and 20 voices are a lot for one channel.
2. In the Home app, open Home Settings > Speakers & TV and allow **Anyone on the Same Network**, with no password. Otherwise the HomePods refuse Chordus.
3. Unpair any stereo pairs you want to sing separately.
4. Quit Airfoil, OwnTone and Music Assistant on this Mac. They use the same clock ports.

## Play the show

1. Open **Chordus.app**. The control page opens in your browser. Allow Local Network and Documents access when macOS asks.
2. Press **Add all minis**, then add the big HomePod and Danny.
3. Press **Auto-cast**. Drag a pod onto a track, or use the menus, to change who sings what.
4. Press **Say name** on a speaker to hear which one it is.
5. Press **Get speakers ready**, then **Sync check**. Every speaker clicks once a second. If one lags, give it a negative Delay (in ms). If one is early, give it a positive one.
6. Press **Play on speakers**. Once the song is loaded, the first sound comes about 2 seconds later. Click anywhere on the timeline to start from there. Space bar plays and stops.

**Get speakers ready** also loads the song into every speaker. Each card shows how much its speaker holds. Wait until they all say "The whole song is loaded", and Wi-Fi trouble during the take no longer matters. After Stop, the song loads again for the next take.

Volume sliders work at once. Changing a track's level, or who sings it, sends that part again, so those speakers pause for a few seconds and come back in step.

A speaker that drops out during the show reconnects and comes in again where the others are.

A part shared by several speakers is turned down on each one, so the balance holds however many sing it.

## Live: whatever this Mac plays

1. Pick **Live: whatever this Mac plays** in the menu at the top.
2. Put speakers on stage and press **Auto-cast**, or hand out the stems yourself.
3. Press **Go live**. The first time, macOS asks whether Chordus may record system audio. Allow it. Chordus only listens while it is live, and nothing is stored or sent anywhere but your speakers.
4. Play something in any app. The Mac itself goes quiet, and the speakers play it a few seconds later.
5. Press **Stop** to give the Mac its sound back.

- **Stems:** vocals (lead, backing), drums (kick, snare, hi-hat, toms), percussion, bass, guitars (electric, acoustic), keys (piano, organ), synth, strings, brass, saxophone, woodwinds, and Everything else.
- **Nothing plays twice, nothing gets lost:** a part with a speaker of its own is taken out of its group. Kick on Danny leaves the rest of the kit on Drums. What nobody has goes to **Everything else**, so give that one a speaker too.
- **Muting a stem removes it from the song.** Mute Vocals for karaoke.
- **Changes** to stems, levels and mutes are heard after the delay, without a gap.
- **Delay:** how far the speakers are behind the Mac. More delay means more sound waits in the speakers, which helps on weak Wi-Fi. Changing it makes every speaker start again.
- **Video** will not match the picture, because the sound comes later.
- The meters show the last seconds of every stem. Right of the red line is what is split already and waits in the speakers.
- If it stays silent, look at System Settings > Privacy & Security > Screen & System Audio Recording and turn on Chordus. Open the app itself for this, not `Chordus.command`: there, macOS asks on behalf of Terminal.

## Sound Glow

HomePods on software 27.2 or newer glow in the colours of the artwork that plays. The first HomePod (2018) does not. Turn Sound Glow on for each HomePod in the Home app, under its settings.

Chordus sends each speaker a picture made of its own voice's colour, so every singer glows in the colour of its track. The **Glow** menu:

- **By voice:** the light moves with the pod's own part.
- **By voice, strong:** the same, with more movement.
- **By voice, plain:** only what the pod does by itself. For a single stem that is not much, because the light is made to follow whole songs.
- **Turret red:** everybody glows red.
- **Off:** no colours.

**Light check** lights up every HomePod mini every two seconds, without a sound. Use it to see whether Sound Glow is on everywhere.

How the light follows one voice: a mini measures the left channel for its light, but plays left and right added together. Chordus puts two tones on the left and the same tones upside down on the right. They drive the light and cancel out before the speaker. What this means in practice:

- It works on the first HomePod mini only, outside a stereo pair. Other speakers get plain sound.
- The mini levels out loudness by itself and takes the tones for part of the music. Quiet parts can come out a little softer. Turn that pod up, or choose plain.
- If you ever hear a high whistle from a pod, choose plain.
- In a show, changing between By voice, strong and plain sends the parts again, so the minis pause for a few seconds. In Live, it is heard after the delay.

## When the Wi-Fi gives way

Every speaker holds a few seconds of sound, so short hiccups pass unheard. In Live that is the delay you chose, minus about a second. When the network stays too slow for longer:

- Speakers that run dry are let go and come back by themselves, at the right place in the song. If the network has room for only some of them, those keep playing and the rest wait.
- The page says how many are quiet. It also says when the slow part is between this Mac and the router.
- **Connection log** has a network section. Every ten seconds it notes how fast the router answers, the Mac's Wi-Fi channel, signal and speed, and the three slowest speakers.

What helps most: connect the Mac with an Ethernet cable. Over Wi-Fi, all sound for all speakers has to cross the air twice, first from the Mac and then to the speakers.

## How it keeps time

A HomePod that is not part of a stereo pair keeps its own clock and plays silence for a sender that insists on another one. Chordus reads each HomePod's clock and tells it when to start in its own time. Other speakers, such as a Phantom, take the clock Chordus runs.

## If something is off

- **macOS will not open the app:** double-click `Chordus.command`. It runs the same app in Terminal and shows its log.
- **No speakers found:** System Settings > Privacy & Security > Local Network, allow Chordus. Or use Add by address.
- **"Could not take the AirPlay clock ports":** the message names the program using them. Quit it, or press the administrator button under the message.
- **A speaker connects but is silent:** press **No sound?** on it. It tries four ways of playing and counts them out loud. Pick the first number you hear, and Chordus keeps that way for every HomePod. If you hear none, keep the Connection log.
- **Stuttering:** wait until the cards say the whole song is loaded, then play. HomePods that are downloading an update answer very slowly, so let updates finish first.
- **A speaker will not finish connecting:** it is probably updating. Press Get speakers ready again later.

## Another song

Press **New show from stems** and choose one audio file per track. Shows live in `shows/`, one folder each.

## What is in here

- `shows/Cara Mia Addio/stems/`: 14 mono WAVs, 44.1 kHz 16-bit, all the same length
- `live/`: the stem splitter: its scripts in `split/`, the model, and its own Python so nothing has to be installed. Without this folder everything but Live still works. To see how fast your Mac splits, run `live/python/bin/python3 live/split/live.py --bench`
- Stem model: [MVSep Mega 53-stem BS-RoFormer](https://github.com/ZFTurbo/Music-Source-Separation-Training/releases/tag/v1.0.21) by ZFTurbo and MVSep, MIT licence, cut down to the 21 stems used here. It runs on Apple's [MLX](https://github.com/ml-explore/mlx). The Mac's sound is captured with [catap](https://github.com/sbetko/catap), MIT licence
- `src/`: source and `build.sh`. `src/splitting/` holds the scripts that split this song
- AirPlay engine: [cliairplay](https://github.com/music-assistant/airplay-cli) v0.5.34 from Music Assistant with changes for Chordus (loading ahead, held starts, patience with slow speakers, fuller packets), GPL-3.0. The changes are in `src/engine-patch/`, the licences in `src/engine-licence/`
