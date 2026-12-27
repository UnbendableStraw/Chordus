# Chordus

A choir of AirPlay speakers. Chordus is a Mac app that plays the separate tracks of a song on separate speakers, all starting on the same instant: one voice per HomePod mini, the bass on the big one. In Live mode it splits whatever your Mac plays into stems and hands those out, up to 20 seconds behind.

- One or more tracks per speaker, on as many speakers as your network can feed. Tested with 22.
- HomePods glow in the colour of their own track and follow it.
- Speakers that drop out come back by themselves, at the right place in the song.
- Works with HomePods and with other AirPlay 2 speakers.

What is new is in the [changelog](#changelog).

## Install

You need a Mac with Apple silicon and macOS 14.2 or newer.

1. Download `Chordus.dmg` from the [Releases page](https://github.com/UnbendableStraw/Chordus/releases). If there is none for this version, it is not out yet, and you can [build it yourself](#build-it-yourself).
2. Open it and drag Chordus to Applications.
3. For Live mode, press **Download the stem models** on Chordus's page. That is 776 MB, once.

**Coming from 1.5 or older?** That version ran from its own folder, with `live/` beside it. The new app brings its own splitter, so you can delete `live/`. Your shows were in `shows/` next to the app. Move them to `Music/Chordus` in your home folder.

## Before the first run

1. Plug the Mac into Ethernet if you can. On Wi-Fi every voice crosses the air twice, and 20 voices are a lot for one channel.
2. In the Home app, open Home Settings > Speakers & TV and allow **Anyone on the Same Network**, with no password. Otherwise the HomePods refuse Chordus.
3. Unpair any stereo pairs you want to sing separately.
4. Quit other AirPlay senders on this Mac, such as Airfoil, OwnTone and Music Assistant. They use the same clock ports.

## Play the show

1. Open **Chordus.app**. The control page opens in your browser. Allow Local Network access when macOS asks.
2. Press **New show from stems** and choose one audio file per part of the song. Chordus comes without a song, so the first show is one of yours.
3. Press **Add all minis**, then add any full-size HomePods and other speakers.
4. Press **Auto-cast**. Drag a pod onto a track, or use the menus, to change who sings what.
5. Press **Say name** on a speaker to hear which one it is.
6. Press **Get speakers ready**, then **Sync check**. Every speaker clicks once a second. If one lags, give it a negative Delay (in ms). If one is early, give it a positive one.
7. Press **Play on speakers**. The first sound comes about 10 to 12 seconds later, once every speaker holds the beginning and the network is quiet. Click anywhere on the timeline to start from there. Space bar plays and stops.

**Get speakers ready** also loads the whole song into every speaker. Each card shows how much its speaker holds. Wait until they all say "The whole song is loaded": then Play starts in about 2 seconds, and Wi-Fi trouble during the take no longer matters. After Stop, the song loads again for the next take.

Volume sliders work at once. Changing a track's level, or who sings it, sends that part again, so those speakers pause for a few seconds and come back in step.

A speaker that drops out during the show reconnects and comes in again where the others are.

A part shared by several speakers is turned down on each one, so the balance holds however many sing it.

## Your room

**Room** above the tracks shows the speakers where they stand.

1. While nothing plays, click a speaker. It plays a short test tone, so you hear which one it is.
2. Drag it to where the sound came from. Chordus remembers the place, for every show.
3. To take a speaker out of the room, drag it to the strip that appears below.

- A click never stops the music. While something plays it only shows the speaker in the list. Press **Stop** to hear tones.
- **Get speakers ready** first makes the tones come quicker, because the speakers are connected already.
- The arrow keys move the speaker that has the focus.
- Drag a speaker onto a track to give it that track, as before. **Rows** brings the old picture back.

## LFE filter

Every speaker card has an **LFE filter**. With it on, the speaker plays only what is below the chosen frequency, like a subwoofer. Above that it falls off by 24 dB per octave: with 120 Hz, a sound at 240 Hz is already 24 dB down, and voices and mids are gone.

- **It plays underneath the others.** They keep the whole sound of their tracks and are not turned down for it, so nothing goes missing.
- **In Live**, what the filter cuts off a stem plays on the other speakers that have the stem, or else on Everything else.
- **A subwoofer for the whole song, in Live:** give the speaker only **Everything else** and turn the filter on. It then plays the low end of all stems. Give Everything else to a normal speaker too.
- **In a show**, give the track to one more speaker without the filter. The page reminds you if a track has none.
- **Auto-cast** treats such a speaker as a subwoofer: Everything else in Live, the bass tracks in a show. The other speakers are cast as if it was not there.
- 100 or 120 Hz is a good start. Lower is tighter, higher gives the bass more tone.

## Live: whatever this Mac plays

1. Pick **Live: whatever this Mac plays** in the menu at the top.
2. Put speakers on stage and press **Auto-cast**, or hand out the stems yourself.
3. If the page offers it, press **Download the stem models**. That happens once and takes 776 MB.
4. Press **Go live**. The first time, macOS asks whether Chordus may record system audio. Allow it. Chordus only listens while it is live, and nothing is stored or sent anywhere but your speakers.
5. Play something in any app. The Mac itself goes quiet, and the speakers play it a few seconds later.
6. Press **Stop** to give the Mac its sound back.

- **Stems:** vocals (lead, backing), drums (kick, snare, hi-hat, toms), percussion, bass, guitars (electric, acoustic), keys (piano, organ), synth, strings, brass, saxophone, woodwinds, and Everything else.
- **Nothing plays twice, nothing gets lost:** a part with a speaker of its own is taken out of its group. Kick on one speaker leaves the rest of the kit on Drums. What nobody has goes to **Everything else**, so give that one a speaker too.
- **Muting a stem removes it from the song.** Mute Vocals for karaoke. The mute and the level of a group count for its parts too.
- **Changes** to stems, levels and mutes are heard after the delay, without a gap.
- **Delay:** how far the speakers are behind the Mac. More delay means cleaner stems, and more sound waiting in the speakers in case the Wi-Fi stumbles. Changing it makes every speaker start again. On Wi-Fi with many speakers, 20 seconds leaves the most room for trouble.
- **Video** will not match the picture, because the sound comes later.
- The meters show the last seconds of every stem. Right of the red line is what is split already and waits in the speakers.
- **The pieces add up:** all stems together are exactly the music that came in. What no stem claims goes to the stems that sound at that moment, and what fits nowhere to Everything else.
- If it stays silent, look at System Settings > Privacy & Security > Screen & System Audio Recording and turn on Chordus. Open the app itself for this, not from Terminal: there, macOS asks on behalf of Terminal.

### Follow the music

Songs do not all use the same instruments, so with a fixed cast some minis sit silent. Two controls under **On stage** change that:

- **Cast what's playing** gives every mini a stem that is playing right now, once. The other speakers stay as they are.
- **Follow the music** keeps doing it by itself (auto-auto-cast):
  - **Minis** take the middle and treble stems that are playing: voices, guitars, keys, synth, snare, hi-hat, percussion, strings, winds. Every stem that plays gets at least one, louder ones get more.
  - **Full-size HomePods** play full range: bass, kick, toms, all voices and Everything else. While nobody sings they also join the loudest stem, so they never play the low end alone.
  - **A Phantom** gets the low end of the whole song through the LFE filter, at 120 Hz unless you picked another frequency. The same goes for any speaker whose LFE filter is on.

How it moves the minis:

- The stems are split a few seconds before you hear them. So a stem that comes in has its minis from the first note on, and a new song starts on the right cast.
- A mini whose stem pauses for about five seconds joins one that plays. In the gap between two songs, or when half of the minis fall silent together, nobody waits that long.
- Your own cast is the starting point: when a stem comes back, the minis you gave it are the first to return.
- When a speaker drops out, others take over its stem until it is back.
- In silence nobody moves.

What stays in your hands:

- **Pin** on a speaker's card keeps its stems while the others move. Changing a speaker by hand pins it too.
- **Back to my cast** puts everything back the way you had it. This also works after Auto-cast.
- Volumes, levels, mutes and the LFE frequency stay yours.

The Connection log lists who was cast when.

### How clean the stems are

There are three ways of splitting. Chordus measures the Mac at the start and takes the best one that fits into the delay. The page shows which one is at work, and from which delay on a better one fits.

- **Best:** four passes over 12 seconds of music. First the voices, with a model made only for them. Then drums and bass from what is left, then everything else from what is left after that. A fourth model tells lead from backing vocals.
- **Good:** two passes over 12 seconds with the 53-stem model.
- **Quick:** one pass over 6 seconds, for short delays and slow Macs. If something else needs the graphics chip, Chordus falls back to this rather than leave a gap, and returns to the better way when there is room.

In a source folder with its own `live/python` and `live/model`, `live/python/bin/python3 live/split/live.py --bench` measures all three.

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

Every speaker holds a few seconds of sound, so short hiccups pass unheard. In Live, a longer delay leaves more of it in the speakers: at least about 5 seconds with a delay of 15, and about 9 with 20. The speakers take turns to get theirs, so that they do not all fill the network at the same moment. When the network stays too slow for longer:

- Speakers that run dry are let go and come back by themselves, at the right place in the song. If the network has room for only some of them, those keep playing and the rest wait.
- The page says how many are quiet. It also says when the slow part is between this Mac and the router.
- **Connection log** has a network section. Every ten seconds it notes how fast the router answers, the Mac's Wi-Fi channel, signal and speed, and the three slowest speakers. In a show it also notes how many milliseconds each speaker is behind.

What helps most: connect the Mac with an Ethernet cable. Over Wi-Fi, all sound for all speakers has to cross the air twice, first from the Mac and then to the speakers.

## How it keeps time

A HomePod that is not part of a stereo pair keeps its own clock and plays silence for a sender that insists on another one. Chordus reads each HomePod's clock and tells it when to start in its own time. Other speakers, such as a Phantom, take the clock Chordus runs.

On busy Wi-Fi those clocks are hard to read. So a show starts only when the network has calmed down, 15 seconds after loading at the latest. While it plays, Chordus keeps checking each speaker and eases it back into step.

## If something is off

- **To see the log while it runs:** start it from Terminal with `/Applications/Chordus.app/Contents/MacOS/Chordus`. Ctrl-C quits.
- **No speakers found:** System Settings > Privacy & Security > Local Network, allow Chordus. Or use Add by address.
- **"Could not take the AirPlay clock ports":** the message names the program using them. Quit it, or press the administrator button under the message.
- **A speaker connects but is silent:** press **No sound?** on it. It tries four ways of playing and counts them out loud. Pick the first number you hear, and Chordus keeps that way for every HomePod. If you hear none, keep the Connection log.
- **Stuttering:** wait until the cards say the whole song is loaded, then play. HomePods that are downloading an update answer very slowly, so let updates finish first.
- **A speaker will not finish connecting:** it is probably updating. Press Get speakers ready again later.

## Where shows are kept

Each show is a folder with its stems and a `show.json`. They live in `Music/Chordus` in your home folder. If there is a folder named `shows` next to the app, Chordus uses that one instead.

## Build it yourself

You need Xcode's command line tools and [Go](https://go.dev/dl/) 1.27.5 or newer (`brew install go`).

1. Build the AirPlay engine. It is a separate program: [src/engine-patch](src/engine-patch) says how.
2. Run `live/setup.sh`. It fetches the Python that Live mode runs on, about 100 MB.
3. Run this, with the engine from step 1:

```
SIGN_ID=- src/release.sh path/to/cliairplay live/python out
```

`out/Chordus.app` is then an app for this Mac only. To pass it on, you need your own Developer ID certificate and Apple's notarisation. The top of the script lists the settings, among them `MODELS_URL`, where Live gets its stem models from. The ones this project publishes are at `https://github.com/UnbendableStraw/Chordus/releases/download/models-1`.

To run the tests: `cd src && go test .`

| Folder | What is in it |
|---|---|
| `src/` | The source, in Go, with the control page in `src/ui/` |
| `src/release.sh` | Builds, signs and packages the app |
| `src/engine-patch/` | The changes to the AirPlay engine, and how to build it |
| `src/splitting/` | The scripts that split the first song Chordus was made for, kept as an example |
| `live/` | The stem splitter for Live mode |
| `app/` | The app's icon and settings |

## Changelog

### 1.8.3

- Shows start together on busy Wi-Fi too: every speaker gets the beginning of the song first, and Chordus waits for the network to calm down. The first sound comes about 10 to 12 seconds after Play, or about 2 if the whole song is loaded already.
- In shows, as in Live, speakers that are out of step are put right while they play.
- The AirPlay engine no longer takes late clock messages for a change of the clock.

### 1.8.1

- Speakers that ran low on sound in Live fill up again. In 1.8 they could stay at about 4 seconds in hand.
- A speaker that comes back too early after a drop-out is put right at once.

### 1.8

- **Your room:** place the speakers where they stand, and click one for a test tone.
- The speaker list has one line per speaker. Click it for the rest.
- Speakers that drift are eased back into step while they play.
- In Live, the speakers take turns to get their sound, which is easier on the Wi-Fi. A delay of 20 seconds is new.
- The app is signed, works from Applications and downloads the stem models itself.
- The AirPlay engine uses OpenSSL 3.
- Opening an older Chordus no longer closes a newer one that runs.
- The licence is now GPL-3.0.

### 1.6 and 1.7

- **Follow the music** and **Cast what's playing:** speakers get the stems that are playing.
- **Best** splitting in Live, with two more models made only for voices.
- **LFE filter** for speakers that should play like a subwoofer.
- **Pin** keeps a speaker's stems while the others move.

### 1.5

- The first version here.

## Credits

- **AirPlay engine:** [cliairplay](https://github.com/music-assistant/airplay-cli) v0.5.34 from Music Assistant, with changes for Chordus (loading ahead, held starts, patience with slow speakers, fuller packets). GPL-3.0. The changes are in `src/engine-patch/`, the licences in `src/engine-licence/`.
- **Stem models,** converted to half precision:
  - every stem: [MVSep Mega 53-stem BS-RoFormer](https://github.com/ZFTurbo/Music-Source-Separation-Training/releases/tag/v1.0.21) by ZFTurbo and MVSep, MIT licence ([the author's statement](https://github.com/ZFTurbo/Music-Source-Separation-Training/issues/245), text in `src/engine-licence/stem-model-MIT.txt`), cut down to the 21 stems used here
  - voices: [BS-RoFormer ft1](https://huggingface.co/anvuew/BS-RoFormer) by anvuew, GPL-3.0
  - lead vocal: [karaoke BS-RoFormer](https://huggingface.co/anvuew/karaoke_bs_roformer) by anvuew, GPL-3.0
- **Live mode** also runs on Apple's [MLX](https://github.com/ml-explore/mlx) and captures the Mac's sound with [catap](https://github.com/sbetko/catap), both MIT licence. The full list is in [live/README.md](live/README.md).
- **Go** and golang.org/x/net are part of the app: `src/GO-LICENSE.txt`.

## Licence

Copyright 2026 the Chordus authors. Chordus is free software under the GNU General Public License, version 3. The text is in `LICENSE`. It comes without any warranty.

Chordus is not made or endorsed by Apple or Devialet. AirPlay, HomePod, Apple TV and Mac are trademarks of Apple Inc. Phantom is a product of Devialet.
