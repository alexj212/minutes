# Using minutes

Records a meeting from this desktop — both sides of it — transcribes it, and
hands the result to a session that writes the notes.

Command output shown below is real output from the target machine, except where
a block is marked *illustrative* — those show the shape of a longer meeting than
anything yet recorded. Measured numbers are called out as measured.

---

## Installing

```
$ make install          # builds both binaries and puts them in ~/bin
$ minutes preflight
```

`make install` places `minutes` and `minutes-capture.exe` together in `~/bin`,
which is on `PATH`. They must stay together: the orchestrator finds the helper
by looking beside itself first, so installing one without the other leaves a
`minutes` that refuses to record and says the helper is missing.

Override the destination with `PREFIX=/somewhere make install`.

It warns if the working tree is dirty, because a dirty build cannot be
reproduced from any commit. What is actually deployed is checkable:

```
$ minutes version
minutes v0.5.0
  built    2026-08-28T11:41:02Z
  platform linux/amd64
  minutes             linux/amd64    /home/you/bin/minutes
  minutes-capture.exe windows/amd64  /home/you/bin/minutes-capture.exe
```

An unstamped build reports its commit and whether the tree was dirty, so this
answers even for something built by hand. `minutes version --json` is the same
thing for a publisher.

**A release is two files, not one.** The orchestrator is a Linux process and the
capture helper is built for whichever OS owns the audio hardware — a Windows
executable here, run over interop. They must land together: an orchestrator
without its helper refuses to record and blames the helper, which is a working
installation of nothing. `version` lists both and says which is missing.

The Windows helper runs from the WSL filesystem through interop — verified,
rather than assumed.

Without installing, both binaries are in `dist/` after `make all` and can be run
as `./dist/minutes`.

### Driving it from a Claude session

`skills/minutes/SKILL.md` is the skill a Claude session loads before touching
this tool. It carries the commands, the refusals that must not be forced past,
and how to answer a delivery brief that arrives in a session's inbox.

Install it by symlink, so the copy a session reads is the one in this repo:

```
$ ln -sfn "$PWD/skills/minutes" ~/.claude/skills/minutes
```

`cmd/minutes/skill_test.go` pins it against `main.go`'s own dispatch — a command
added here and not written there fails the build. A session already running does
**not** see a new or edited skill; skills are read when a session starts.

### Where recordings go

`~/minutes` by default, or `$MINUTES_ROOT`, or `--root` per command.

Deliberately not a relative path. Once `minutes` is on `PATH` it gets run from
wherever you are standing, and a relative default would scatter meetings across
whichever directories you happened to be in — and then `minutes list` would show
none of them, because it would be looking beside the current directory too.

**At a measured 1.33 GB/hour, keep an eye on that directory.** Nothing prunes it.

## Before anything: ask the machine

```
$ minutes preflight
platform: wsl
helper:   /c/projects/minutes/dist/minutes-capture.exe
  mic     ok   wasapi-capture   Microphone (2- Insta360 Link)  48000 Hz, 2 ch, 32-bit  — carrying signal
  system  ok   wasapi-loopback  Speakers (Realtek(R) Audio)  44100 Hz, 2 ch, 32-bit  — opened; no audio observed

Both tracks can be captured.

No audio was observed on the system track. That is expected when
nothing is playing, and it is also what a dead capture path looks like —
this cannot tell them apart. Play something for a second and run this
again to settle it.
```

Exit code 0 means a recording started now would capture both sides. Non-zero
means it would not, and the output says why.

**Run this before a meeting you care about**, not after. Preflight opens and
starts both endpoints rather than just listing them, because a device that
enumerates and then refuses to start is exactly the failure worth catching
early. The alternative is a file of the right length, with a waveform in it,
that plays — and is missing half the conversation.

The two tracks commonly run at *different* sample rates. That is normal and
handled; they are aligned by timestamp, not by sample count.

**`ok` used to mean two things and only checked one.** Opening a device and
getting audio out of it are separate claims, so each track now says which was
established:

| | Means |
|---|---|
| `carrying signal` | audio arrived and varied. The capture path works end to end |
| `opened; no audio observed` | the device opened and nothing came out. **Not a fault** on the system track — the render endpoint is idle until something plays |
| `opened; every sample identical` | audio arrived and never changed: denied, muted, or a dead cable. A refusal on the microphone |
| `opened; signal not checked` | the probe could not run. Nothing was established either way |

The microphone refuses on the last two and the system track never refuses on
any of them. That is deliberate, and the costs run opposite ways: a silent
microphone means recording a meeting you are absent from, discovered
afterwards, while a silent system track is the ordinary state before every
meeting — refusing there would block valid recordings to prevent a problem that
usually is not one.

Which leaves `opened; no audio observed` genuinely ambiguous on the system
track: it is what a working idle endpoint looks like *and* what a dead capture
path looks like, and preflight cannot tell them apart. It says so rather than
picking one, and you can settle it in two seconds by playing something and
running it again.

---

## Recording

### Recording one application instead of the whole machine

System-wide capture takes everything that plays, so a video in another window
becomes dialogue in the transcript, attributed to a participant and
indistinguishable from one. To take only the meeting:

```
$ minutes apps
  APPLICATION                PID
♪ Zoom.exe                   28056    playing
♪ obs64.exe                  7972     playing
  firefox.exe                23276

$ minutes start --name "vendor call" --app Zoom
  capturing: Zoom.exe (pid 28056) only
```

`--app` matches a pid exactly or a substring of the executable name, and prefers
a process that is actually playing over one merely holding a session open.

**It refuses rather than widening.** A name that matches nothing, or matches two
processes, is an error listing what it saw — because naming the wrong process
records silence, and that is discovered after the meeting. Falling back to
system-wide would be the same failure wearing a helpful face.

Without `--app` the capture is system-wide, which always works and needs no
process discovery. That remains the default.

### Where the notes will go

Name it when you start, because that is when you know what the meeting is about:

```
$ minutes start --name "vendor call" --to homelab
```

Leave `--to` off and it goes to **this machine's own session** — the `wsl` core
session here, discovered from the node directory shabadoo keeps beside its
socket. That default is the safe one, and the reason is worth understanding:

**Delivering to your own machine's session is not publishing.** The transcript
stays on the machine that made it, and a session with a person behind it reads
it and decides where the notes actually belong. Delivering to another project
hands a meeting to somebody else.

So a recording bound for the core session is **delivered automatically** once it
has been transcribed. One bound for any other project is stored and waits, and
`minutes deliver` picks the destination up so nobody retypes it:

```
$ minutes stop
...
not delivering automatically: "homelab" is not this machine's own session, and
sending a meeting to another project is publishing rather than filing.
Use `minutes deliver`.
```

Automatic delivery also stops if the transcript has stretches where the far end
was silent, for the same reason `minutes deliver` refuses them: those may be the
room rather than the meeting.

### The usual way: start, and walk away

```
$ minutes start --name "sprint planning"
┌──────────────────────────────────────────────┐
│  ● RECORDING — microphone and system audio   │
└──────────────────────────────────────────────┘
  id:       2026-08-25-104604-sprint-planning
  files:    recordings/2026-08-25-104604-sprint-planning
  segments: 5m0s

  stop with:  minutes stop 2026-08-25-104604-sprint-planning
```

`start` returns immediately and the recording continues without it — a meeting
is longer than a command. It survives the shell closing.

It refuses if something is already recording, since that would capture the same
meeting twice and make a bare `stop` ambiguous. A recording that has stopped and
is only being transcribed does not count: start the next meeting straight away,
and the two transcriptions share the GPU. Equally, `minutes stop` never touches
one that is only transcribing — capture is over, and the signal would only
cancel the transcript. Pass `--force` if you really
want both. It also refuses if the disk holds less than fifteen minutes of
recording, and warns below two hours. At a measured **1.33 GB/hour** for both
tracks, a long meeting is not a small file.

```
$ minutes stop
  ○ stopped

  system     11.0s   4 segment(s)  peak -25.5 dBFS  Speakers (Realtek(R) Audio)
      [00] system-000.wav      3.0s at    0.0s
      [01] system-001.wav      3.0s at    3.0s
      [02] system-002.wav      3.0s at    6.0s
      [03] system-003.wav      2.0s at    9.0s
  mic        11.0s   4 segment(s)  peak  -2.6 dBFS  Microphone (2- Insta360 Link)
```

`stop` with no argument stops the recording that is running. `stop <id>` names
one explicitly.

Stopping is a request, not a kill: the helper finishes the packet in hand,
closes its segments and writes the final manifest. That takes a moment and is
worth it.

**Transcription then starts by itself, in the background.** `stop` returns as
soon as the audio is safe on disk — measured at about a tenth of a second — and
the supervisor carries on transcribing. `minutes list` shows the recording as
`transcribing` until it is done.

It runs in the background rather than in `stop` because it takes a while.
Measured on a real two-hour call: **30 minutes** to transcribe both tracks, or
about 7.4x real time. Blocking `stop` on that would hold the terminal open long
after the meeting ended.

Turn it off with `"afterStop": false` under `transcription` in the config, and
run `minutes transcribe` by hand instead.

**Or transcribe as you go.** `minutes config set transcription.live true`
transcribes each 5-minute segment as soon as it is finished, while the meeting
is still being recorded. The wait after `stop` is then just the last segment on
each track and the merge — about a minute and a half, however long the meeting
was — instead of a quarter of the meeting's length.

- The transcript is identical to one made after stop. Each segment was always
  transcribed on its own, so the only change is when. The per-segment results
  are kept in `transcribe-cache/` inside the recording, keyed on each segment's
  hash: a segment that a resume reopened and appended to is transcribed again,
  and so is everything if you change the model.
- It is **off by default** because it puts whisper on the GPU during the call,
  at reduced CPU priority. Whether that disturbs a video call on your machine
  is worth checking on a meeting you could afford to lose.
- It runs **only on a local backend**. With `openai` configured it says so at
  the start and the recording is transcribed after it stops, as before —
  uploading a meeting while it is still happening would send it before anybody
  had decided to keep it.
- If the model fails mid-meeting, live transcription says so once and stops;
  the recording carries on, and transcription after stop reports the error
  properly.
- `minutes transcribe` uses the cache too, so re-running one after a failure
  does not redo the segments that already succeeded.

### The other way: record in the foreground

```
$ minutes record --duration 15m --name "standup"
```

Same pipeline, runs until the duration elapses or Ctrl-C. Useful when you want
to watch it, and for testing.

### Managing what you have

```
$ minutes list
  ID                           STATE          LENGTH     SIZE  TRANSCRIPT   DELIVERED
  2026-08-25-140144-standup    stopped         73.5s   27.1MB  312 lines    homelab
                               standup
  2026-08-25-093012-vendor     stopped        903.0s  334.0MB  —            —
                               vendor call

  2 recording(s), 361.1MB in /home/you/minutes
```

`TRANSCRIPT` is `—` until `minutes transcribe` has run, and carries a `↑` if
that meeting's audio was sent off this machine. `DELIVERED` names the project
its notes went to, or says `(on disk only)` if the agent was unreachable and the
brief was written locally instead.

### Knowing it is recording without asking

While a recording runs, `~/.config/minutes/recording` holds what it is:

```json
{ "id": "2026-08-25-104604-standup", "name": "standup",
  "dir": "/home/you/minutes/2026-08-25-104604-standup", "pid": 3869780 }
```

It is removed when capture ends — not when transcription ends — and a marker
whose process has died is ignored and cleaned up, so the machine never claims to
be recording forever.

For a shell prompt:

```sh
[ -f ~/.config/minutes/recording ] && echo "● REC"
```

A notification also goes out on start and stop, through shabadoo's agent socket
if it is reachable. Both are best effort: neither is a reason not to record.

This exists because `minutes list` only tells you if you think to ask, and the
times that matter are the times you do not.

### Removing them:

```
$ minutes rm 2026-08-25-093012-vendor
$ minutes rm --older-than 720h            # everything over 30 days
```

There is also a policy, applied by `minutes prune`:

```json
{ "retention": { "keepDays": 90, "keepUndelivered": true } }
```

`keepDays` removes anything older, `keepCount` keeps only the newest N, and
`keepUndelivered` protects recordings whose notes never went anywhere. **It is
off unless configured**, because deleting somebody's meetings without being
asked is worse than using their disk. `minutes prune --dry-run` says what would
go. Nothing runs it for you; a cron line does that if you want one.

`rm` refuses to delete a recording whose notes were never delivered, because
that loses the only copy of a meeting nobody has read — pass `--undelivered`
when that is what you want. It refuses to touch a recording that is still
running, shows what it is about to remove and how much that frees, and asks
before doing it unless given `--force`.

At **1.33 GB/hour**, this is not housekeeping you can put off indefinitely.

### While it runs

```
$ minutes list
● 2026-08-25-104604-sprint-planning  recording        2.5s  sprint planning
  2026-08-25-093012-standup          stopped         11.0s  standup
```

The `●` marks a recording that is actually running. `status` gives the detail:

```
$ minutes status
  id:    2026-08-25-104604-sprint-planning
  state: recording (supervisor pid 3869780)
  since: 2026-08-25T10:46:04-04:00
```

`status` reconciles the manifest against reality. A directory that claims to be
recording with no supervisor alive reports as **interrupted**, not as
`recording` — trusting the file alone would report a meeting as still being
captured hours after the thing capturing it went away.

---

### If a track goes quiet

Sixty seconds into a recording, any track that has not delivered a single audio
packet raises a notification naming it:

    ⚠ no audio on the mic track after 1m0s — if the meeting has started,
      it is not being recorded

**It is a measurement, not a diagnosis.** A loopback stream delivers nothing at
all while the render endpoint is idle, and it is idle until something plays — so
starting the recorder before you join the call will produce this for the system
track, correctly and harmlessly. If the meeting has started and you see it, that
track is not recording, and everything on it will be missing from the
transcript.

It notifies rather than writing to the log, because the log is a file. On
2026-08-27 a 44-minute standup recorded zero microphone frames; the helper wrote
exactly that into `recorder.log`, the transcript was delivered with one side of
the conversation missing, and nobody read the line for two days.

### Stopping itself when nobody is there

Off unless configured, because the direction it fails in is the expensive one:
stopping a recording that is still a meeting loses the rest of it until somebody
notices a dialog.

```
$ minutes config set silence.stopAfterSeconds 120
silence.stopAfterSeconds: 0 → 120
```

It needs **every** track quiet. Either one alone means the opposite of what it
looks like — a quiet microphone while the far end talks is somebody listening,
and a quiet system track while the microphone carries speech is an ordinary
meeting with nothing playing. And a track that has delivered *nothing* disarms
the check rather than counting as quiet, because one dead endpoint would
otherwise stop a meeting the other track is recording fine. That case says so:

    auto-stop cannot fire yet: system has delivered no audio at all, so there
    is nothing to call quiet.

It retracts that if the track turns up later — `auto-stop is armed now: every
track is delivering audio` — because a track that starts late re-arms the check.

**So to test auto-stop, play something for a few seconds first and then go
quiet.** A render endpoint nothing has opened delivers no packets at all, so
"say nothing, play nothing" disarms the check by design and the recording runs
to full duration. That reads as the feature being broken and it is the feature
working. True on any freshly booted machine, not only one whose tap is
misbehaving.

**And check the threshold against your own room.** A microphone floor above
`thresholdDBFS` means a silent room never counts as quiet, and auto-stop can
never fire at all. One Mac measured -27.9 dBFS with nobody in the room, 17 dB
above the -45 default. The per-segment peaks in `minutes list` are where to read
your floor from.

On Windows the tray raises a dialog, its icon goes grey, and its menu becomes
**Start recording**. Clicking that resumes **the same meeting**:

    ~/minutes/2026-09-08-140312-standup/
      mic-000.wav … mic-003.wav      before
      ← 4m12s of padded silence →
      mic-004.wav …                  after

One directory, one manifest, one transcript. The resumed audio is placed at its
true offset from the original epoch, so the gap is the silence it actually was
rather than a second meeting starting at zero.

Two things fall out of that and are worth knowing:

- **Segment index comes from the absolute offset**, so a resume after a short
  gap lands back in the segment it left. That file is reopened and appended to,
  not replaced — and its peak, packet count and padding are carried forward,
  because a segment whose loud half is before the gap must not report the quiet
  half's peak and get skipped as too quiet to transcribe.
- **The endpoint must not have changed.** Appending 44100 into a file declared
  48000 is the "plays fine, 8% fast, every timestamp slides" corruption, so a
  format change refuses the resume rather than producing it.

**Where there is no indicator there is no button**, so on macOS the recording
finishes normally instead of waiting for a click nobody can make.

The pause is written into the manifest and stated in the delivery brief. Padded
silence and a meeting nobody spoke in are identical in the audio, and the
session writing the notes has no other way to tell them apart.

### The tray icon

On Windows a red dot sits in the tray for as long as the recording runs. Right
click it:

    2026-08-29 standup          (the meeting)
    recording — 12m04s          (updates every second)
    ─────────────────────────
    Stop recording
    Open folder

**Stop recording asks; it does not kill.** The tray writes one line to the
orchestrator, which ends the recording exactly the way `minutes stop` and a
Ctrl-C do — one path to ending a recording rather than three, so the manifest is
finished and the transcript queued the same way however it was asked for. The
icon stays until the recording has actually stopped, because until then it still
is recording.

It is a separate binary from the capture helper. A GUI message loop beside two
real-time audio threads is a way to drop packets for a reason nobody will find,
and the tray dying must not take the recording with it. If it cannot start, the
recording goes ahead and says so — refusing to record because an icon would not
draw protects the wrong thing.

## Transcribing

```
$ minutes transcribe
  local-whisper:small — audio stays on this machine.

  transcribing 4 file(s) with small on cuda (audio stays on this machine)

  5 lines in 17s — 0 you, 5 everyone else
  recordings/2026-08-25-123708-two-track-proof/transcript.txt
```

Both tracks are transcribed separately and merged on the shared clock, so every
line arrives already attributed. *Illustrative* — a two-sided exchange, which no
recording here contains yet (see [gaps.md](gaps.md#4-claimed-but-not-verified)):

```
[00:04:12] You:    I think Friday is more realistic given the migration.
[00:04:19] Others: That works. Karyn, can you own the notes?
```

Your track is you; the other track is everyone else. No diarization model is
involved and there is nothing for one to get wrong.

### Audio does not leave this machine unless you say so

The default backend is local whisper, and there is deliberately **no fallback
that reaches the network** when it fails — the failure mode of such a fallback
is that a confidential meeting is uploaded on the day the GPU driver breaks.

Configure at `~/.config/minutes/config.json` (override the path with
`$MINUTES_CONFIG`):

```json
{
  "transcription": {
    "backend": "local-whisper",
    "model": "small",
    "language": "en",
    "device": "cuda"
  }
}
```

| Field | Meaning |
|---|---|
| `silence.stopAfterSeconds` | stop the recording after this many seconds with **every** track quiet. `0`, the default, never stops. |
| `silence.thresholdDBFS` | what counts as quiet, e.g. `-45`. Blank uses the default. Read your room's floor from the per-segment peaks in `minutes list`. |

`minutes config unset KEY` returns a setting to unset, which is **not** the same
as setting it to the default value — the display prints `(default)` rather than
a number, and without `unset` the only way back across that line is editing the
JSON by hand.
| `backend` | `local-whisper` (default) or `openai`. Naming a hosted backend is the act that lets audio leave. |
| `model` | Whisper size locally (`tiny`…`large-v3`), or an API model name. |
| `language` | Skips language detection. Leave empty to detect. |
| `device` | `cuda` or `cpu`, local only. |
| `afterStop` | Transcribe automatically in the background when a recording stops. Default `true`. |
| `live` | Transcribe each segment as it finishes, during the recording. Local backends only. Default `false`. |

Delivery lives under `delivery`:

| Field | Meaning |
|---|---|
| `to` | Default destination. Defaults to this machine's own session. |
| `coreSession` | The destination allowed to receive a meeting automatically. |
| `auto` | Deliver to the core session once transcribed. Default `true`. |

Retention lives under `retention`: `keepDays`, `keepCount`, `keepUndelivered`.
All off by default.
| `baseUrl` | Points a hosted backend at anything OpenAI-compatible. |
| `apiKeyEnv` | *Name of* the environment variable holding the key — never the key itself, because a config file gets copied, committed and pasted into bug reports. |

Override per run with `--backend` and `--model`. An unknown backend name is an
error, not a quiet substitution to something that works.

Which backend ran, and whether the audio left, is printed before the run and
written into both the manifest and the transcript. It is a question somebody may
have to answer later, possibly to somebody else.

### Choosing a model

On this machine (RTX 2080 SUPER, 8.6 GB), `tiny` and `small` were compared on
the same 16-second clip with known ground truth:

| Model | Download | Result |
|---|---|---|
| `tiny` | 39 MB | Words mostly right, and it hallucinated a sentence nobody said |
| `small` | 244 MB | Essentially verbatim — one name misspelled. **The default** |
| `medium` / `large-v3` | 769 MB / 1.5 GB | Not tested here. Both fit the available VRAM |

The first run with a given model downloads it, which is slow and silent. Pull it
before a meeting rather than after one.

---

## Delivering

```
$ minutes deliver --to homelab
  notes requested from homelab
```

The transcript goes to that project's session inbox with a brief asking for
decisions, action items with owners, and open questions. The human gets a
notification.

**It refuses if the transcript has stretches where the far end was silent**,
because those may be the room rather than the meeting — on a real call that was
thirteen minutes of somebody's family. Read it, then either write it up:

```
$ minutes deliver --to homelab --notes notes.md
  notes delivered to homelab (no transcript sent)
```

which sends your notes and nothing else — no transcript, no path to one — or
pass `--include-flagged` if the whole thing is genuinely fine to hand over.

**`--to` is required.** Which project a meeting's notes belong to is a judgment
call, and this program does not make it — nor does it write the notes. It
assembles the material and states the ask; a session driven by a person does the
rest.

If the agent is unreachable, the brief is written to `delivery.md` in the
recording directory, the command says so, and it exits zero. A recorder that
lost a meeting because a coordinator blipped would be worse than one that never
integrated at all.

No credential is involved anywhere. The socket is
`~/.config/shabadoo/agent.sock`, mode 0600 in your own directory, so being able
to open it means already being you.

---

### When delivery does not happen

Two failures, one behaviour: the brief is written to `delivery.md` in the
recording directory, the manifest records the delivery as degraded, and the
command exits zero because nothing was lost.

- **The agent is unreachable.** Transient. A recorder that lost a meeting
  because a coordinator blipped would be worse than one that never integrated.
- **The destination is unknown.** *Final.* The coordinator routes only to
  destinations it has already seen — a project in its node's startable folder
  list. One that has never been opened is refused at send time and **nothing is
  queued for it**; it will not arrive when somebody starts that session later.
  `shaba folders` lists what is addressable, and adding a folder to the boot
  list makes it addressable before it has ever run.

## Importing a recording another device made

```
minutes import rec.ogg --meta rec.json
```

For the wearable recorder, or anything that hands over a finished recording
of one microphone. The audio can be Ogg Opus as it comes off the device, a WAV,
or anything else ffmpeg reads; it is decoded to 16 kHz mono and cut into the
same five-minute segments a capture makes, then transcribed. `--no-transcribe`
stops after the import; `--name` and `--to` work as they do for `start`.

`--meta` is the device's details file. Three things are read from it:

| Field | Becomes |
|---|---|
| `title` | the recording's name |
| `started_at`, `time_source`, `time_sync_age_s` | the start time every transcript time is measured from, and a line in the brief saying how far to trust it. With no `started_at` the file's modification time stands in, and says so |
| `bookmarks_s` | `[bookmark 00:12:03]` markers in the transcript, and a list in the brief |

`audio.sha256`, if present, is checked and a mismatch is refused: a transfer
that truncated the file would otherwise be transcribed as the whole meeting.
**Location is never read.** The details file is kept beside the audio as
`source.json`, mode 0600, and nothing that travels carries where anybody was.

**Running it again is safe**, which is what lets a coordinator resend after a
lost answer. An earlier import is found by the audio's SHA-256 — not the start
time, which without a details file is the file's modification time and changes
with every download — and the device id only detects a clash:

| Exit | Meaning | Retry? |
|---|---|---|
| 0 | imported, or `already imported <ID>` — which also finishes a missing transcript | no |
| 1 | bad input: ffmpeg cannot decode it, or `audio.sha256` does not match | no |
| 2 | usage | no |
| 3 | that device id is already a recording of **different** audio; nothing changed | no — a person decides |
| 75 | try later: another import holds the lock, a write failed, or transcription failed after the audio was safe | yes |

One import runs at a time per root (`.import.lock`, released by the kernel if
the process dies), and an import found unfinished — its process killed — is
replaced by the next attempt unless it was somehow delivered.

**On timing**: a 3-hour 16 kbps Opus file took 20–24 s to import with
`--no-transcribe` on this machine, 17 s of it ffmpeg decoding. It is not a
file copy; anything calling it under a deadline needs headroom over that.

An import differs from a captured meeting in three ways, and the tool enforces
all three rather than leaving them to be remembered:

- **Nobody is credited.** One microphone hears everyone, so every line is
  unattributed — the same rule as any one-source recording.
- **It says a body-worn device made it**, in the transcript header and the
  brief, because the people near it did not join a call. `--wearable=false`
  is for a device that was not worn.
- **It is never delivered automatically, and `deliver` refuses it without
  `--reviewed`.** The check that marks private room audio compares the two
  tracks, so it cannot fire on a recording with one. A person reads the
  transcript; `--reviewed` is them saying they have.

## A whole meeting, start to finish

```
minutes preflight                        # before it starts
minutes start --name "vendor call"       # when it starts
minutes stop                             # when it ends — transcription starts itself
minutes list                             # until it stops saying "transcribing"
minutes deliver --to homelab             # where the notes belong is still your call
```

---

## What ends up on disk

```
recordings/2026-08-25-104604-sprint-planning/
  manifest.json      what everything beside it is
  mic-000.wav        your track, 5-minute chunks
  mic-001.wav
  system-000.wav     everyone else's track
  system-001.wav
  transcript.txt     the merged conversation, readable
  transcript.json    the same, structured, with per-line times and tracks
  recorder.log       the detached supervisor's output
  recorder.pid       removed when it stops cleanly
```

Audio is plain WAV on disk and metadata is in the manifest beside it — never
blobs in a database, because a database gets copied by every backup.

Useful manifest fields:

| Field | Why you would look at it |
|---|---|
| `state` | `recording`, `stopped`, or `failed`. Cross-check with `minutes status`. |
| `tracks[].segments[].peakDBFS` | How loud each chunk was. `-999` means silent. |
| `tracks[].segments[].paddedFrames` | Gap-fill — how long nothing was playing. |
| `tracks[].segments[].complete` | `false` means the recording was interrupted mid-chunk. |
| `tracks[].reanchors` | Non-zero means the device clock and wall clock disagreed. |
| `transcript.audioLeftMachine` | Whether this meeting was sent to a third party. |
| `epochQPC100ns` | The instant both tracks call zero. |

---

## Installing it on the other machines

`minutes` is distributed through shabadoo, so a node gets it the same way it
gets anything else:

    make publish              # from a machine that has built a complete set
    shabadoo upgrade --tool minutes --all

**A release is a set, and only the machine that built it can publish it.** On
this host that is the Linux orchestrator plus the Windows helper it drives over
interop; on the Mac it is the Linux-equivalent orchestrator plus the CoreAudio
helper, which needs Xcode and a signing identity. **No host can build both**, so
each publishes its own and the coordinator merges them. A node with no set for
its platform is skipped rather than failed — that is not the same as being
behind, and telling it otherwise would have it either install nothing forever or
chase a version that cannot exist for it.

`make publish` refuses two things before it uploads, because only this tool
knows what a complete copy of itself looks like:

- **A dirty tree.** The stamp would read `-dirty`, which names no commit, so a
  node running it could not be told what it is running. `ALLOW_DIRTY=1`
  overrides it and says so on the way past.
- **An incomplete set.** A set missing its helper installs fine, starts fine,
  and fails at the moment somebody tries to record. That is the worst time to
  discover it, so it is caught here instead.
- **A degraded set.** Every component present, and one of them will not work
  properly on the machine that installs it — a macOS helper signed ad-hoc
  carries a designated requirement that is a hash of its own bytes, so the
  consent grant it earns here does not survive the trip. `ALLOW_DEGRADED=1`
  publishes anyway, and the reason travels with the set either way.

`version --json` reports the third of these as a `degraded` string on the
component, in words meant for whoever installs it. **It is measured from the
binary on disk, never remembered from the build** — the helper being published
is not necessarily the one the build script produced, and a field recording what
a script intended is the same mistake as a manifest naming the machine a
recording did not come from.

## When something is wrong

**"Refusing to record: …"** — a pre-start check found a problem and named it:
an endpoint that will not capture, another recording already running, or not
enough disk. Nothing was recorded, deliberately.

**A recording came out `failed`.** The device went away mid-meeting — unplugged,
disabled, or the default endpoint changed. The manifest's `error` says which.
Everything captured before that point is intact and still listed; the recording
is simply shorter than the meeting was.

**A track came out SILENT.** `record` and `stop` exit non-zero and say so. For
the system track it usually means nothing was playing, or the meeting is on an
output that is not the Windows default endpoint. Check `minutes preflight`
against the device the meeting is actually on.

**`status` says `interrupted` while transcribing.** The supervisor died partway
through the transcript. The audio is complete and safe — only the transcript is
missing, and `minutes transcribe` will produce it.

**`status` says `interrupted`.** The supervisor died without stopping cleanly.
Every completed segment is intact, the manifest is valid, and the in-progress
segment is playable up to the last sync — at most five seconds, or a quarter of
a segment when segments are shorter.

**A stretch is marked "the other side was silent".** The far end said nothing
for over two minutes, so the call may have dropped or the other party stepped
away. **What the microphone picked up there may be the room, not the meeting** —
on a real call this caught thirteen minutes of private household conversation
sitting in the middle of a work transcript. Read those stretches before sending
a transcript anywhere.

**"dropped N microphone line(s) that were echoes"** — the meeting was on speakers,
so the microphone also heard the far end and the same words were transcribed on
both tracks. The echoes are removed from your track. **Headphones avoid this
entirely** and are worth preferring: attribution is exact with them.

**"whisper failed on device cuda"** — set `device` to `cpu` in the config, or fix
the GPU. It will not silently fall back, because a silent fallback to the
network is how confidential audio gets uploaded.

**"the shabadoo agent is not reachable"** — expected when no agent is running.
The brief is on disk at `delivery.md`; nothing was lost.

**A `429` on delivery** — the coordinator is throttling. Notes go out once per
meeting, so reaching that limit means something is sending in a loop. Do not
retry; find the loop.

---

## Command reference

| Command | What it does |
|---|---|
| `minutes version [--json]` | What this build is, and whether the helper is installed beside it. |
| `minutes preflight` | Report whether both tracks could be captured now. Non-zero if not. |
| `minutes apps` | List processes producing audio, for `--app`. |
| `minutes start [--name N] [--to PROJECT] [--app APP] [--segment 5m]` | Begin recording and return. `--app` captures one application only. |
| `minutes stop [ID] [--root DIR]` | Stop and report. Defaults to the running one. |
| `minutes status [ID] [--root DIR]` | Show a recording's state and segments. |
| `minutes list [--root DIR]` | List recordings with size, transcript and delivery. `●` marks a live one. |
| `minutes rm [ID...] [--older-than D] [--undelivered] [--force]` | Remove recordings. Refuses undelivered ones by default. |
| `minutes prune [--dry-run] [--force]` | Apply the retention policy. Off unless configured. |
| `minutes record [--duration D] [--name N] [--segment 5m]` | Record in the foreground. |
| `minutes transcribe [ID] [--backend B] [--model M]` | Transcribe and merge both tracks. |
| `minutes import AUDIO [--meta FILE] [--name N] [--to PROJECT] [--no-transcribe]` | Bring in a recording another device made, and transcribe it. |
| `minutes deliver [ID] --to PROJECT [--notes FILE] [--include-flagged] [--reviewed]` | Hand it to a session; tell the human. An import needs `--reviewed`. |

| Environment | Effect |
|---|---|
| `MINUTES_ROOT` | Where recordings are kept. Default `~/minutes`. |
| `MINUTES_MARKER` | The recording marker file. Default `~/.config/minutes/recording`. |
| `MINUTES_HELPER` | Path to the Windows capture helper. Default: beside the `minutes` binary. |
| `MINUTES_CONFIG` | Path to the config file. |
| `MINUTES_WHISPER` | Path to the whisper binary. |
| `SHABADOO_SOCKET` | Path to the agent socket. |

See [gaps.md](gaps.md) for what this does not do yet, and
[status.md](status.md) for what is built and what is still assumed.
