# Backstage Relay

Shows performers and stage managers where the show is in the script, as an
overlay on the backstage video relay.

The QLab operator presses a hotkey each time they turn a page. QLab sends an
OSC message to this app, and the app draws the page number, scene, a line such
as "Page 14, Scene 3, Act 2. Two pages to Scene 4.", show and act clocks, and
any message from stage management over the camera picture in OBS.

It is for situational awareness only. Do not call cues from it.

```
QLab Mac ──OSC/UDP 7400──▶ backstage-relay ──▶ /overlay   (OBS Browser Source)
iPad / phone ──web 7480──▶       │         ──▶ /          (control page)
                                 └──▶ state, show data, layout and logs on disk
```

One program, no other software needed. It runs on the OBS Mac, starts at
login, restarts itself if it stops, and remembers the page across restarts.

## Install on the OBS Mac

1. Download `install.sh` and `backstage-relay-darwin-amd64` (Intel) or
   `backstage-relay-darwin-arm64` (Apple silicon) from the
   [Releases page](https://github.com/bstudios/cueb-backstage-relay/releases) into the same folder.
2. In Terminal, in that folder:

```bash
bash install.sh
```

The control page opens in your browser when it is running. Run the same
command again with a newer download to upgrade; show data and layout are kept.

Three things to set on the Mac itself:

- **Log in automatically** (System Settings → Users & Groups), so the relay
  and OBS come back after a power cut.
- **Never sleep** (System Settings → Energy Saver / Lock Screen).
- **Firewall**: if the macOS firewall is on, allow incoming connections for
  `backstage-relay` when asked. If nobody clicks Allow, QLab and iPads cannot
  reach it.

To remove it: `bash scripts/uninstall.sh`.

## Set up OBS

Add a **Browser** source above the camera:

| Setting | Value |
|---|---|
| URL | `http://localhost:7480/overlay` |
| Width / Height | your OBS canvas size, e.g. 1920 × 1080 |
| Shutdown source when not visible | off |
| Refresh browser when scene becomes active | off |

Set the same size on the **Layout** page of the app. If they differ the
overlay still scales to fit, keeping its shape.

## Set up QLab 5

1. **Workspace Settings → Network → Patches**: add a patch, type *OSC
   message*, destination the OBS Mac's IP address, port `7400`, UDP.
   The address is shown on the relay's control page.
2. Make a **Network cue** using that patch, type *OSC message*, with the
   message `/relay/page/next`.
3. In that cue's **Triggers** tab, give it a **Hotkey**. Pressing the hotkey
   fires the cue without moving the playhead.
4. For drift correction, add Network cues with `/relay/page/set 42` at known
   points and fire them from your show cues (for example in a group, or as an
   auto-continue).
5. Press the hotkey and check the **Connection** box on the control page: it
   shows the last OSC message received, where from, and how long ago.

## OSC messages

Send to UDP port 7400. The `/relay` prefix is optional. Numbers may be sent as
numbers or as text.

| Message | What it does |
|---|---|
| `/relay/page/next` | Next page. A repeat within 250 ms is ignored as a double press. |
| `/relay/page/prev` | Previous page |
| `/relay/page/set 42` | Jump to a page |
| `/relay/scene/next`, `/relay/scene/prev` | Jump to the first page of the next or previous scene |
| `/relay/scene/set 3` or `/relay/scene/set 2 3` | Jump to a scene, or to act 2 scene 3 |
| `/relay/act/set 2` | Jump to the start of an act |
| `/relay/message "Beginners please"` | Show a message until cleared |
| `/relay/message "Five minutes" 30` | Show a message for 30 seconds |
| `/relay/message/clear` | Clear the message |
| `/relay/live` | Normal display |
| `/relay/pause` or `/relay/pause "Technical rehearsal"` | Replace page tracking with a label (default "Relay paused") |
| `/relay/cover` or `/relay/cover "Back soon"` | Cover the whole picture with a card |
| `/relay/hide` | Show nothing: camera only |
| `/relay/mode live` (or `paused`, `covered`, `hidden`) | The same four, as one message |
| `/relay/clock/start` | Start or resume both clocks |
| `/relay/clock/pause` | Pause both clocks (interval, or a show stop) |
| `/relay/clock/act` | New act: act clock back to zero, show clock carries on. If paused, it also restarts both. |
| `/relay/clock/reset` | Stop both clocks and put them at zero |
| `/relay/qr on`, `/relay/qr off` | Show or hide the QR code on the overlay |
| `/relay/reset` | Pre-show reset: page 1, clocks zero, message cleared, live |
| `/relay/ping` | Does nothing; useful for testing the link |

The clocks behave like a stopwatch with laps. The show clock counts running
time, so it stops during the interval. A typical show: `clock/start` at curtain
up, `clock/pause` at the interval, `clock/act` at the start of Act 2.

Messages show in every mode, including hidden. If the show has no scene list,
`scene/set`, `scene/next` and `act/set` just set the numbers shown.

Without QLab, send a test message from Terminal:

```bash
"$HOME/Library/Application Support/BackstageRelay/bin/backstage-relay" send /relay/page/set 12
```

## The web pages

Open `http://<OBS Mac address>:7480/` from any device on the theatre network.
The control page shows a QR code for that address; **Show QR on overlay** puts
the same code on the relay picture so an iPad can scan it.

- **Control**: page up and down, set page, scene jumps, display mode, messages,
  clocks, a live preview of the overlay, and the OSC link check.
- **Show data**: title, last page, the page each scene starts on, and a message
  for any individual page. The bottom of the page lists what every page will show.
  Export and import keep one file per production.
- **Layout**: drag boxes to move them and drag the corner to resize. Set the
  canvas size, text size, colours and which elements are shown.

### Page messages

Every page gets an automatic line built from the scene list. To override one
page, add a row under **Page messages**. Both the automatic wording and page
messages can use `{page}`, `{lastPage}`, `{title}`, `{act}`, `{scene}`,
`{sceneName}`, `{nextAct}`, `{nextScene}`, `{nextSceneName}`, `{toNext}` (2),
`{toNextPages}` (2 pages) and `{toNextWords}` (Two pages).

There is no login. Anyone on the network can change the display, so keep this
on the isolated theatre network.

## How it stays up

- **Restart**: `launchd` starts it at login and restarts it within about two
  seconds if it ever exits.
- **State on disk**: every change is written to `state.json` with an atomic
  replace. After a crash or power cut it comes back on the same page with the
  clocks still right, because clocks are stored as start times.
- **Overlay**: receives the whole state every time, never a difference, so a
  missed update cannot cause drift. It reconnects by itself. After 8 seconds
  without contact it fades the page, scene and clocks so nobody trusts a stale
  number, and restores them when contact returns.
- **Bad input**: unreadable packets and unknown messages are logged and
  ignored. Page numbers are held between 1 and the last page.
- **Damaged files**: an unreadable saved file is renamed to `*.bad` and
  defaults are used.
- **No internet needed**: fonts, scripts and the QR code are all built in.
- **Logs**: every message is logged with its time and sender, so drift can be
  traced after a show. There are two copies:
  - `Backstage Relay log.txt` on the Desktop is the long-term record. At
    10 MB it is renamed `Backstage Relay log.1.txt` and a new file starts;
    five older files are kept and the oldest is deleted, so it never takes
    more than about 60 MB. Move or delete the files whenever you like.
  - `~/Library/Application Support/BackstageRelay/logs/relay.log` is capped at
    5 MB plus one older file.

The first time it runs, macOS may ask whether `backstage-relay` can access
files in the Desktop folder. Click Allow, or the Desktop log is not written
(everything else still works). To put that log elsewhere or turn it off, run
the program with `-log /some/path.txt` or `-log ""`. `-log-size` (MB) and
`-log-keep` (number of older files) change the limits.

UDP can lose a packet, so a missed page turn is possible. The `page/set` cues
are the cure; put one at the start of each scene.

## Pre-show checklist

1. Control page opens on the stage manager's iPad.
2. Press the QLab hotkey: the page goes up, and **Connection** shows the
   message arriving from the QLab Mac.
3. Show data shows the right production.
4. **Pre-show reset** on the control page (or `/relay/reset` from QLab).
5. Overlay visible on the backstage screen.
6. First cue of Act 1 fires `/relay/clock/start`; the first cue of each later act fires `/relay/clock/act`.

## If something is wrong

| Symptom | Check |
|---|---|
| Hotkey does nothing | Connection box on the control page. Nothing arriving: QLab patch address and port, network cable, macOS firewall. "Not understood": typo in the cue's message. |
| Overlay is faded | The app is not answering. It should return within seconds; if not, run `install.sh` again and read `logs/launchd.log`. |
| No overlay in OBS | Display mode may be Hidden. Otherwise open `http://localhost:7480/overlay` in a browser on the OBS Mac. |
| Page is wrong | Set it from the control page. Check `relay.log` afterwards for double or missing presses. |
| Port already in use | Install with other ports: `RELAY_HTTP_PORT=7580 RELAY_OSC_PORT=7500 bash install.sh` |

## Development

Needs Go 1.23 or newer. The one dependency (QR code generation) is vendored.

```bash
make test
```

```bash
make e2e
```

```bash
make soak SOAK=30m
```

`make test` runs unit and integration tests with the race detector. `make e2e`
runs the real binary and drives the pages in headless Chromium, including a
kill and restart (needs Node and Playwright). `make soak` floods it with OSC,
junk packets and reconnecting browsers, then checks for leaks. `make dist`
builds the release binaries.

To release: on GitHub open **Actions → CI → Run workflow**, type the next
version (such as `v1.0.0`) and run it on `main`. CI tests, builds, and creates
the release with the binaries and `install.sh` attached. Do not create the
release by hand: releases here are immutable, so files cannot be added to one
after it is published.

Run it locally with `go run . -data ./relay-data` and open
`http://localhost:7480/`.

## Licence

MIT. See [LICENSE](LICENSE).
