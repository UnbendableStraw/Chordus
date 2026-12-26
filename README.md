# Chordus

A choir of AirPlay speakers. Chordus is a Mac app that plays the separate tracks of a song on separate speakers, all starting on the same instant: one voice per HomePod mini, the bass on the big one. In Live mode it splits whatever your Mac plays into stems and hands those out, a few seconds behind.

- One or more tracks per speaker, on as many speakers as your network can feed. Tested with 18.
- HomePods glow in the colour of their own track and follow it.
- Speakers that drop out come back by themselves, at the right place in the song.
- Works with HomePods and with other AirPlay 2 speakers.

## Install

You need a Mac with Apple silicon. In Terminal:

    git clone https://github.com/UnbendableStraw/Chordus.git
    cd Chordus
    ./live/setup.sh
    open Chordus.app

`live/setup.sh` is only for Live mode, which needs macOS 14.2 or newer. It downloads about 1.6 GB (a Python of its own and the stem model) and keeps about 800 MB, all inside `live/`. Skip that line if you only want to play stems you already have.

If you download the ZIP instead, macOS blocks the app on its first start, because it is not notarized by Apple. Allow it under System Settings > Privacy & Security, or use `git clone`. Keep `Chordus.app` and `live/` in the same folder.

## Before the first run

1. Plug the Mac into Ethernet if you can. On Wi-Fi every voice crosses the air twice, and 20 voices are a lot for one channel.
2. In the Home app, open Home Settings > Speakers & TV and allow **Anyone on the Same Network**, with no password. Otherwise the HomePods refuse Chordus.
3. Unpair any stereo pairs you want to sing separately.
4. Quit other AirPlay senders on this Mac, such as Airfoil, OwnTone and Music Assistant. They use the same clock ports.

## Play a show

1. Open **Chordus.app**. The control page opens in your browser. Allow Local Network access when macOS asks, and access to the folder Chordus is in.
2. Press **New show from stems** and choose one audio file per track. Chordus does not come with a song.
3. Press **Add all minis**, then add your bigger speakers.
4. Press **Auto-cast**. Drag a pod onto a track, or use the menus, to change who sings what.
5. Press **Say name** on a speaker to hear which one it is.
6. Press **Get speakers ready**, then **Sync check**. Every speaker clicks once a second. If one lags, give it a negative Delay (in ms). If one is early, give it a positive one.
7. Press **Play on speakers**. Once the song is loaded, the first sound comes about 2 seconds later. Click anywhere on the timeline to start from there. Space bar plays and stops.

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
- **Nothing plays twice, nothing gets lost:** a part with a speaker of its own is taken out of its group. Kick on the big speaker leaves the rest of the kit on Drums. What nobody has goes to **Everything else**, so give that one a speaker too.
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

## Where shows are kept

Each show is a folder with its stems and a `show.json`. They live in `shows/` next to the app if that folder exists, otherwise in `Music/Chordus`. Git ignores `shows/`, so your songs and the names of your speakers stay on your Mac.

## Build it yourself

    ./src/build.sh

This runs the tests and puts a fresh build into `Chordus.app`. It needs [Go](https://go.dev/dl/) (`brew install go`) and Xcode's command line tools. The AirPlay engine inside the app is a separate program: [src/engine-patch](src/engine-patch) says how to build that one.

| Folder | What is in it |
|---|---|
| `Chordus.app` | The app, ready to run |
| `src/` | Its source, in Go, with the control page in `src/ui/` |
| `src/engine-patch/` | The changes to the AirPlay engine |
| `src/splitting/` | The scripts that split the first song Chordus was made for, kept as an example |
| `live/` | The stem splitter for Live mode. To see how fast your Mac splits: `live/python/bin/python3 live/split/live.py --bench` |

## Credits and licences

- **AirPlay engine:** [cliairplay](https://github.com/music-assistant/airplay-cli) v0.5.34 from Music Assistant, with changes for Chordus (loading ahead, held starts, patience with slow speakers, fuller packets). GPL-3.0. The changes are in `src/engine-patch/`, the licences in `src/engine-licence/`.
- **Stem model:** [MVSep Mega 53-stem BS-RoFormer](https://github.com/ZFTurbo/Music-Source-Separation-Training/releases/tag/v1.0.21) by ZFTurbo and MVSep, MIT licence, cut down to the 21 stems used here.
- **Live mode** also runs on Apple's [MLX](https://github.com/ml-explore/mlx) and captures the Mac's sound with [catap](https://github.com/sbetko/catap), both MIT licence. The full list is in [live/README.md](live/README.md).
- **Go** and golang.org/x/net are part of the app: `src/GO-LICENSE.txt`.

Not affiliated with Apple. HomePod, AirPlay and Mac are trademarks of Apple Inc.
