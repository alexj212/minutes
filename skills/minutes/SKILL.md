---
name: minutes
description: Use this skill for the meeting recorder on this desktop — "record this meeting", "start recording the standup", "am I recording?", "stop the recording", "transcribe that call", "send the notes to homelab", "what meetings do I have", "clean up old recordings", "why did that track come out silent". ALSO use it when a meeting transcript or delivery brief arrives in this session's inbox asking for decisions, action items and open questions — that brief comes from this tool and this skill says how to answer it. ALSO use it before filing, moving, copying or preserving a meeting transcript anywhere — a transcript is a credential store and must never land in a git repository. ALSO use it when a recording made by another device — the wearable — needs bringing in. Covers preflight/apps/start/stop/status/list/import/transcribe/deliver/rm/prune, the refusals that must never be forced past, and the rules about audio and transcripts leaving the machine.
version: 1.0.0
---

# minutes

Records a meeting from this desktop — **both sides of it** — transcribes it, and
hands the material to a session that writes the notes. `minutes` and
`minutes-capture.exe` are on `PATH` in `~/bin`; the source is `/c/projects/minutes`.

The name is the deliverable. Capturing audio is the mechanism; a meeting that
produces no durable record of what was decided is the problem being solved.

## When to use

- Starting, stopping or checking a recording of a live meeting.
- Listing, transcribing, delivering, or cleaning up past recordings.
- Diagnosing a recording that came out silent, failed or interrupted.
- **Writing the notes** when a delivery brief lands in this session's inbox.

Do **not** use for:
- Recording **inside WSL** as the audio source. `RDPSink.monitor` only carries
  audio from Linux apps inside WSL, so a Teams/Zoom/browser meeting never
  touches it. The tool captures Windows audio through interop and refuses
  otherwise — see Platform below.
- Summarising an arbitrary audio file. This records meetings; it is not a
  general transcription service. The one exception is `minutes import`, for
  recordings a known device (the wearable) made — see below.

## What is installed

```bash
minutes version          # build, and whether the capture helper is beside it
minutes version --json   # same, machine-readable
```

A release is **two files** — the orchestrator and a capture helper built for
whichever OS owns the audio hardware. `version` lists both and says which is
missing, which is the answer when recording fails and blames the helper.

## Before the meeting

```bash
minutes preflight        # exit 0 means a recording started now captures both sides
```

**Run this before a meeting that matters, not after one.** Preflight opens and
*starts* both endpoints rather than listing them, because a device that
enumerates and then refuses to start is exactly the failure worth catching
early — the alternative is a file of the right length, with a waveform, missing
half the conversation.

Say this to the user once, when they set up a call: **prefer headphones.** On
speakers the microphone also hears the far end, the same sentence is
transcribed on both tracks, and short fragments can evade echo removal and be
misattributed to them. With headphones the problem does not exist and
attribution is exact.

To capture one application instead of the whole machine:

```bash
minutes apps                                  # ♪ marks processes actually playing
minutes start --name "vendor call" --app Zoom
```

System-wide is the default and always works; `--app` avoids a video in another
window becoming dialogue in the transcript. `--app` **refuses** a name matching
nothing or matching two things — do not widen it back to system-wide to get
past that, and do not guess a process name.

## Recording

```bash
minutes start --name "sprint planning"        # returns immediately; outlives the shell
minutes start --name "vendor call" --to homelab
minutes status                                # what is running, since when
minutes list                                  # ● marks a live one
minutes stop                                  # stops the running one; transcription starts itself
```

`--name` at start is worth insisting on: it is the only moment anyone knows what
the meeting is about, and it becomes the recording id and the notes' title.

`stop` is a request, not a kill — the helper finishes the packet in hand and
writes the final manifest. **Never Ctrl-C or `kill` the capture helper** to end
a recording: a recording that was captured perfectly gets reported as failed
that way. Stopping is closing its stdin, which only `minutes stop` does.

Transcription then runs **in the background**, at roughly 7x real time — a
two-hour call took 30 minutes. `minutes list` shows `transcribing` until done.
Do not block a turn waiting on it; check back.

With `transcription.live` on, finished 5-minute segments are transcribed
*during* the recording, so after `stop` only the last few minutes are left —
about a minute and a half whatever the meeting's length. It is off by default
because it runs the model on the GPU during the call, and it **refuses a hosted
backend**: that would upload the meeting while it is still happening. The
transcript is the same either way; only when it is ready changes.

There is also a foreground form, which runs until the duration elapses or the
terminal is interrupted:

```bash
minutes record --duration 15m --name "standup"
```

Prefer `start` for a real meeting. `record` holds a terminal for the length of
the call, and anything that closes that terminal takes the recording with it —
it is for watching the pipeline work, not for a meeting that matters.

`--segment` sets the chunk length, default five minutes. Leave it alone unless
testing: it is what bounds the damage from an interrupted recording, and shorter
chunks mean more files rather than more safety.

Whether a recording is live, without asking the tool:

```bash
[ -f ~/.config/minutes/recording ] && echo "● REC"
```

### The tray icon

On Windows a red dot appears in the tray for the length of the recording. Right
click it for the meeting's name, how long it has been going, **Stop recording**
and **Open folder**.

Stopping from the tray is the same as `minutes stop` — it asks the orchestrator,
which finishes the manifest and queues transcription the usual way. It is not a
kill.

**It is disclosure, not control.** The point is that somebody in the room can
see a recording is happening without being told. If it fails to start, the
recording continues and says so; do not treat that as a reason to stop, and do
not suggest disabling it.

### A microphone that is denied looks exactly like one that is working

**`preflight` now catches this, and it is worth knowing why it had to.** On
macOS a denied microphone *opens*: the audio unit starts, the format reads back,
every call returns success, and the samples are all zero. Nothing in the capture
path can see it. A real meeting recorded the far end and none of the operator
while preflight said `mic ok`.

The check is **"is the signal constant"**, never "is it quiet". A real
microphone in a silent room still varies — preamp noise, room tone. A signal
with no variation at all is denied, muted, or unplugged.

If preflight refuses for this, the fix is a permission or a cable, not a volume
control. Every segment also carries `constant` in the manifest, so it can be
checked afterwards on any machine.

**A recording with a constant track will not auto-deliver.** It is stored, and
`minutes deliver` sends it if the user asks — half a meeting reaching a
summariser as a normal brief is the failure being avoided.

### If a track stops producing audio

Sixty seconds in, a track that has delivered nothing raises a notification:

    ⚠ no audio on the mic track after 1m0s — if the meeting has started,
      it is not being recorded

**Tell the user immediately.** It is a measurement, not a diagnosis: a loopback
stream delivers nothing while the render endpoint is idle, so seeing it for the
`system` track before the call starts is normal. Seeing it once the meeting is
under way means that track is not recording and everything on it will be absent.

This exists because a real 44-minute standup recorded zero microphone frames and
nobody noticed for two days.

## Delivering — this is a judgment call, and not the tool's

A recording bound for **this machine's own core session** is delivered
automatically once transcribed. Anything else is stored and waits, because
sending a meeting to another project is *publishing* rather than filing.

```bash
minutes deliver --to homelab                  # names the project whose session writes it up
minutes deliver --to homelab --notes notes.md # sends your write-up, and no transcript at all
```

The destination is what `--to` says, else what the recording was *started* with,
else `delivery.to` from the config. If none of those named one it **errors**
rather than picking — every one of those three was named by a person at some
point, and which project a meeting belongs to is not a guess this program makes.
Do not make it on the user's behalf either: ask which project.

Run `deliver` from a durable directory. It refuses from `/tmp` and friends,
because the message it sends names paths that a reader — possibly days later,
since mail waits for a session to start — would find gone.

If the shabadoo agent is unreachable the brief is written to `delivery.md` in
the recording directory and the command exits zero. That is expected, not a
failure — say so and move on. A `429` is the coordinator's loop guard; notes go
out once per meeting, so hitting it means something is sending in a loop. Do not
retry — find the loop.

### A refused delivery is final, not queued

If `deliver` reports the destination is unknown, **the message was not queued and
will not arrive later.** The coordinator only routes to destinations it has
already seen; a project nobody has opened is refused at send time and nothing is
kept for it. The brief is written to `delivery.md` in the recording directory and
nothing is lost — but do not tell the user it was sent.

`shaba folders` lists what is addressable. Adding a folder to the boot list makes
it addressable before it has ever been opened.

An unreachable agent is different and transient: same fallback, and retrying
later is reasonable.

## Stopping itself when the room goes quiet

**Off unless somebody turns it on**, and the reason is the direction it fails
in: stopping a recording that is still a meeting loses the rest of it until a
human notices a dialog, and a genuine two-minute pause — a break, a demo nobody
narrates, somebody reading a document — is an ordinary thing for a meeting to
contain.

```
minutes config set silence.stopAfterSeconds 120   # 0, the default, never stops
minutes config set silence.thresholdDBFS -45      # what counts as quiet
minutes config unset silence.thresholdDBFS        # back to unset, not to -45
```

**`unset` is not `set` to the default value**, and the display draws the
difference — `(default)` rather than a number. Use it to undo a probe: a
threshold left loose is a recording that stops while somebody is still talking,
and on a machine with no indicator there is no button to carry on.

**It needs EVERY track quiet, never one.** A quiet microphone while the far end
talks is somebody listening; a quiet system track while the microphone carries
speech is an ordinary meeting with nothing being played. Only both together mean
the room has gone.

**A track that has delivered nothing disarms it rather than counting as quiet**,
and it says so in the log — otherwise one dead endpoint would stop a meeting the
other track is recording perfectly well. It re-arms and says so if that track
starts late. If auto-stop is configured and never seems to fire, that message is
why.

**To test it, play something for a few seconds first, then go quiet.** A render
endpoint that nothing has opened delivers no packets at all, so "say nothing,
play nothing" disarms the check by design and the recording runs to full
duration — which reads as the feature being broken. Waking the tap is what arms
it; the silence after is what it measures. True on any freshly booted machine,
not just one whose tap is misbehaving.

**Check the threshold against the room before trusting it.** A microphone floor
above `thresholdDBFS` means a silent room never counts as quiet and auto-stop
can never fire. One Mac measured -27.9 dBFS with nobody in the room, well above
the -45 default. `minutes list` reports per-segment peaks, which is where to
read your own floor from.

On Windows the tray raises a dialog and its menu becomes **Start recording**.
Clicking it **resumes the same meeting**: same directory, same manifest, one
transcript, with the gap sitting in the audio as the silence it was. The icon
goes grey while stopped, because a red dot over a recording that is not running
is a false disclosure.

**Where there is no indicator — macOS, or Windows with the tray helper
missing — there is no button to press**, so the recording finishes normally
rather than waiting for a click nobody can make. Auto-stop still works; resuming
does not.

**Tell the user the meeting has a hole in it.** A pause is recorded in the
manifest and stated in the delivery brief, because padded silence and a meeting
nobody spoke in are identical in the audio. Never write notes that treat a
stopped stretch as a lull.

## A transcript is a credential store

**People read passwords, tokens and addresses aloud on calls.** A verbatim
transcript of a working meeting is therefore closer to a secrets file than to a
document, and it should be handled like one.

This is written from an incident rather than a worry. Two transcripts were
preserved before their recordings were deleted — the right instinct, 105 KB
against 5.2 GB, the only surviving record of a two-hour meeting — and filed
beside the notes in a project's `docs/`. One of them contained **a root password
read aloud, with its character substitutions spelled out, and the host to try it
on.** Untracked, not gitignored, in a repo twenty commits ahead of a work
remote: one `git add -A` from being published. It was caught by somebody else
looking.

- **Raw transcripts live outside every git repository.** The notes go in the
  repo; the transcript never does. Preserving one is reasonable — leave it in
  `~/minutes`, or somewhere no `git add` will ever reach.
- **Read a transcript for credentials before writing notes from it, and never
  reproduce one in the notes.** Say that a credential was disclosed and that it
  needs rotating. The notes are the thing that travels.
- **Deleting our copy is cleanup, not remediation.** It was spoken on a call, so
  it exists on the far end and in whatever else was recording. The credential
  still has to be rotated by a person.

**And do not trust a keyword scan.** Grepping for
`password|secret|token|credential` is decoration here, because the thing being
looked for is by its nature not labelled. In the incident above the clean file
returned zero hits — **and so would the dirty one have.** Its password was
spoken as an ordinary two-word phrase with the substitutions described in words
rather than typed, and the only
keyword hit in the whole file was an unrelated garbled line nine seconds
earlier. (The phrase itself is deliberately not reproduced here: it is a
credential that has not been rotated, and a document arguing against writing
secrets down is a poor place to keep one. The evidence does not need it — what
makes the point is that it was ordinary words with the substitutions described
aloud, which is exactly why nothing labelled it.)

So a scan that finds nothing has established nothing. *"I do not know whether
this is clean"* is the correct thing to write down, and the expected answer —
not a failure to check properly. Saying it is clean is a claim, and reading a
two-hour transcript end to end is what backs it.

## Writing the notes when a brief arrives

The brief states the ask: **decisions**, **action items with owners**, **open
questions**. Beyond that:

0. **Check the project for notes before writing any, and check by opening the
   file.** A brief arriving is not evidence that notes are missing — it is only
   evidence that this tool asked. A 1:1 was written up in full before somebody
   noticed notes for it had existed since the day of the meeting.

   **But a matching date is not a matching meeting, and that is the more
   expensive mistake.** One day held two calls with the same person: a
   97-minute one at 10:54 and a 46-minute one at 13:06, on unrelated subjects.
   A note existed for the second, so the first read as already done — and its
   transcript was about to be deleted, which would have lost the meeting
   outright. What separated them was opening the file and finding a different
   length, a different time and a different attendee.

   So the two answers are "already filed, and I confirmed it is this meeting"
   and "not filed". *Probably filed* is neither.
1. **Read the flagged stretches before quoting anything.** A brief may carry
   stretches marked *the other side was silent* — the far end said nothing for
   over two minutes. What the microphone picked up there may be the room rather
   than the meeting; on a real call this was thirteen minutes of somebody's
   family. Never paste those into notes, a file, or a message to another project.
2. **Say in the notes that the meeting was recorded.** Recording is a trust
   matter and in some places a legal one. A missing disclosure gets noticed; it
   is cheap now and awkward after the first meeting somebody did not know about.
3. **Attribution has a caveat when echoes were dropped.** If the brief reports
   suppressed microphone lines, the meeting was on speakers — treat single-line
   attributions with suspicion rather than quoting them as verbatim.
4. **File the notes — and only the notes — where they belong in the project**,
   and say where you put them. That judgment is the reason a session gets the
   brief at all. **The transcript does not go with them**, and neither does any
   credential found in it: see *A transcript is a credential store* above. The
   earlier wording of this step said "file the notes" and was read as licence to
   file the transcript beside them, which is how a root password reached a work
   repository.

## Importing a recording another device made

    minutes import rec.ogg --meta rec.json [--name NAME] [--to PROJECT] [--no-transcribe]

For the wearable recorder: Ogg Opus as it comes off the device (or a WAV, or
anything ffmpeg reads), plus the device's details file. ffmpeg decodes it to
16 kHz mono and it is cut into the same five-minute segments a capture makes,
then transcribed (unless `--no-transcribe`). From the details file it takes the
title, `started_at` (every transcript time is measured from it, so the clock
source and sync age are recorded and stated in the brief), and `bookmarks_s`,
which appear as `[bookmark 00:12:03]` in the transcript. If the file carries
`audio.sha256` and the audio does not match, the import is refused.

**Importing the same recording again is safe.** Sameness is the audio's
SHA-256, not the name or start time, so a resend or a second download prints
`already imported <ID>` and exits 0 — and finishes the transcription if the
first attempt never did. Exit codes, for anything that retries:

| Exit | Meaning | Retry? |
|---|---|---|
| 0 | imported, or already imported (first line says which) | no — done |
| 1 | the input is bad: undecodable, or not the file its details describe | no |
| 2 | usage | no |
| 3 | the device id belongs to **different** audio already here; nothing was changed | no — a person decides |
| 75 | try later: another import is running, a write failed, or the transcription failed after the audio was safely imported | yes |

An import that died part-way is replaced by the next attempt; one that was
delivered is never replaced.

**Location is not read.** The details file is kept beside the audio as
`source.json` (0600) and nothing that travels — manifest, transcript, brief —
carries where anybody was. Do not copy it into notes.

What an import is, and what that means for you:

- **No speaker labels.** One microphone hears everyone. Never attribute lines.
- **Recorded by a body-worn device.** The people near it did not join a call
  and may not have known. The notes must say a wearable made the recording.
  `--wearable=false` is for a device that was not body-worn.
- **Never delivered by itself, and refused by hand until reviewed.** The guard
  that catches private room audio needs a far-end track, so it cannot fire on
  an import. `minutes deliver` refuses until it is given `--reviewed`, which is
  **the person's word that they read the transcript** — ask them; never pass it
  on your own judgment.

## Refusals that must not be forced past

Each of these exists for a failure discovered after the meeting, when nothing
can be redone. Bring the refusal to the user; do not clear it on their behalf.

| Refusal | The flag that overrides it | Why not to reach for it |
|---|---|---|
| transcript has far-end-silent stretches | `--include-flagged` | may be the room, not the meeting — read it first, or send a write-up with `--notes` |
| `rm` on a recording whose notes never went anywhere | `--undelivered` | that is the only copy of a meeting nobody has read |
| something is already recording | `--force` | records the same meeting twice and makes a bare `stop` ambiguous. A recording that is only *transcribing* does not trigger this — start the next meeting normally |
| `--app` matched nothing, or two things | (none) | naming the wrong process records silence |
| preflight says an endpoint will not start | (none) | the recording would be missing half the conversation |
| preflight is **waiting** for a permission dialog | (none) | nothing is broken; somebody has to answer it. Do not report this as a failure |
| preflight says `system ... opened; no audio observed` | (none) | **not a failure and not a refusal.** The render endpoint is idle until something plays, which it is before every meeting. It is also what a dead capture path looks like and preflight cannot tell them apart — if it matters, play something for a second and run it again |
| an imported recording has not been reviewed | `--reviewed` | only a person who has read the transcript may say this. A wearable records people who never agreed to a meeting, and nothing automatic checks it |
| a one-source recording carries **no speaker labels** | (none) | with nothing captured from the far end the microphone holds whoever was in the room, not the operator. Never re-attribute those lines |

## Audio leaves this machine only when told to

The default backend is **local whisper on the GPU**, and there is deliberately
no fallback that reaches the network — the failure mode of such a fallback is a
confidential meeting uploaded on the day the GPU driver breaks.

**Never set `--backend openai`, or edit `backend` in the config, unless the user
asks for it in those words.** `minutes transcribe --model <size>` overrides the
model for one run without touching the config — `small` is the default and is
right for meetings; `tiny` is faster and hallucinates on quiet audio. Which backend ran, and whether the audio left, is
written into the manifest and the transcript, and `minutes list` marks such a
meeting with `↑`. It is a question somebody may have to answer later.

### Reading and changing settings

`minutes config` shows what is actually in effect and says when there is no
file, so "this is a default" and "this is what somebody chose" do not look
alike. `minutes config set KEY VALUE` changes one, validating it first; an
unknown key is refused with near-misses rather than silently ignored, which is
what hand-editing the JSON used to do.

`minutes config set --help` lists the keys. They are `transcription.{backend,
model, language, device, baseUrl, apiKeyEnv, afterStop, live}`,
`delivery.{to, coreSession, auto}` and
`retention.{keepDays, keepCount, keepUndelivered}`.

**`transcription.backend` is the one covered by the rule above.** Setting it to
`openai` prints a warning saying every future recording will be uploaded —
do not run it unless the user asked in those words.

## Disk

**1.33 GB/hour** for both tracks, measured. Nothing prunes automatically.
`minutes list` totals the directory; `minutes rm --older-than 720h` and
`minutes prune --dry-run` are the cleanup, and `prune` does nothing unless a
retention policy is configured — `minutes config set retention.keepDays 30` is
how it gets configured. Mention the total when it gets large rather than
deleting anything unprompted.

## When something is wrong

| Symptom | What it means |
|---|---|
| `Refusing to record: …` | a pre-start check found a problem and named it. Nothing was recorded, deliberately |
| state `failed` | the device went away mid-meeting. `manifest.json`'s `error` says which; everything before that point is intact |
| a track came out SILENT | usually nothing was playing, or the meeting is on an output that is not the Windows default endpoint. Check `preflight` against the device the meeting is actually on |
| `status` says `interrupted` | the supervisor died. Completed segments are intact, the manifest is valid, at most a few seconds of the in-progress segment is lost |
| `interrupted` while transcribing | audio is complete and safe; only the transcript is missing. `minutes transcribe` produces it |
| `dropped N microphone line(s) that were echoes` | the meeting was on speakers. Headphones avoid it entirely |
| `auto-stop is not armed` | a track has delivered no audio at all, so there is nothing to call quiet. Auto-stop will not fire until it does |
| a recording stopped by itself | `silence.stopAfterSeconds` is set and every track went quiet. Nothing is broken; the tray offers **Start recording** to carry on with the same meeting |
| `whisper failed on device cuda` | set `device` to `cpu` in the config or fix the GPU. It will not silently fall back |
| `the shabadoo agent is not reachable` | expected with no agent running. The brief is at `delivery.md`; nothing was lost |

## Platform

| Platform | State — what is **built**, not what is designed |
|---|---|
| **Windows, driven from WSL** | records. WASAPI capture + loopback, helper started over interop |
| **macOS** | records. HAL audio unit for the microphone, a CoreAudio process tap for system audio. Needs an audio-capture permission grant once. `preflight` **blocks until somebody answers the dialog**, so run it before the meeting rather than at it. The grant belongs to **whatever launched the helper**, not to the helper, so it can be revoked by that program updating — signing `minutes-capture` does not protect it. If that launcher has the hardened runtime without `com.apple.security.device.audio-input`, macOS raises **no dialog at all** and the Microphone pane's toggle does nothing: a launcher defect, not a recorder one |
| **native Linux desktop** | **refuses.** The PulseAudio path (source + `<sink>.monitor`) is designed and not built |
| **WSL as the audio source** | **refuses on purpose** — `RDPSink.monitor` carries only audio from Linux apps inside WSL, so a Teams/Zoom/browser meeting never touches it |

It also refuses when WSL interop is disabled, because the helper cannot be
started — and says so rather than falling back to the PulseAudio device that is
sitting right there looking like it would work.

## On disk

`~/minutes` by default (`$MINUTES_ROOT`, or `--root`). Per recording:
`manifest.json`, `mic-NNN.wav` / `system-NNN.wav` (5-minute chunks),
`transcript.txt`, `transcript.json`, `recorder.log`, and `transcribe-cache/`
(the model's output per segment — transcript text, so it is as sensitive as
the transcript and goes wherever the recording goes).

Other environment: `MINUTES_MARKER`, `MINUTES_HELPER`, `MINUTES_CONFIG`,
`MINUTES_WHISPER`, `SHABADOO_SOCKET`.

Depth beyond this: `/c/projects/minutes/docs/usage.md` (full walkthrough),
`docs/gaps.md` (what it does not do yet), `CLAUDE.md` (why it is built this way).
