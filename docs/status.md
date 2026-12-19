# Where this stands

Last updated 2026-08-28, after the first real meeting recorded on macOS —
capture through delivery, end to end.

The plan is in [CLAUDE.md](../CLAUDE.md); this is what became of it. It exists
so that the difference between *built*, *proven*, and *assumed* stays visible,
because on this project that distinction has repeatedly been the thing that
mattered.

---

## The plan, and what became of it

| Phase | Status | What it delivers |
|---|---|---|
| **R1** — Windows capture | **done** | Two tracks, framed and timestamped, from MSVC over WSL interop |
| **R2** — orchestrator | **done** | Segments, manifest, `start`/`stop`/`status`/`list`, storage on disk |
| **R3** — transcription | **done** | Per track, merged on the shared clock, local by default |
| **R4** — summary and delivery | **done, reshaped** | Delivery to a session's inbox; summarising moved out of the worker |
| **Import** | **done** | `minutes import` for recordings another device made — built for the wearable recorder, proven on a real 5.4-minute recording re-encoded as 16 kbps Opus. Never auto-delivered; `deliver` needs `--reviewed` |
| **R5** — macOS | **done** | CoreAudio process tap through a private aggregate, same framed-stdout shape. The whole pipeline runs there, not only capture |

### Two deliberate departures

**Summarising is not in the worker.** The build order put it there. The machine
has no local model and no API key, and adding either meant a multi-gigabyte
download or a per-meeting cost to do a job the driving session already does. So
the worker assembles the material and states the ask; a session writes the
notes. That is the same argument that already governed *which project* the notes
belong to: it is a judgment, and a session makes it.

**Local transcription is the default, not hosted.** The build order assumed the
default would send audio to a third party and said to make that explicit. This
machine has a usable GPU, so the confidential path is also the convenient one.
Audio leaves only when a hosted backend is named in the config, and there is no
fallback that reaches the network when the local path fails — the failure mode
of such a fallback is a confidential meeting uploaded on the day the GPU driver
breaks.

---

## What is measured

Every number here came off the target machine. Nothing is estimated.

| | | |
|---|---|---|
| Track alignment | **0.37 ms** | Two streams at 48000 and 44100, independently started, cross-correlated on speaker bleed |
| Segment boundaries | **exact** | 176400 frames at 44.1 kHz, 192000 at 48 kHz, joins continuous |
| Device clock vs wall clock | **0.1 ms over 13 s** | Which is why the sample counter, not the wall clock, carries the timeline |
| Transcription | **~7.4× real time** | whisper `small`, CUDA, RTX 2080 SUPER, on a two-hour call; both tracks, so a meeting is twice its length in audio. A 5-minute recording measured 9.6× on 2026-12-09, model load included. CPU is far slower |
| Transcription from the cache | **identical, 0.07 s** | 2026-12-09, a real 5-minute recording: fully cached, whisper never ran, and the 52 lines and 30 withheld matched a cold run exactly |
| Tail after `transcription.live` | **9 s** | Same recording with only the last segment pair uncached: 2 of 4 files transcribed, mostly model load, same transcript. A long meeting's tail is at most one 5-minute pair, about 90 s |
| Disk | **1.33 GB/hour** | Both tracks, 16-bit PCM |
| `stop` latency | **~0.1 s** | Returns when audio is safe; transcription continues detached |
| Crash cost | **≤ 5 s** | `SIGKILL` mid-segment: completed segments intact, manifest valid, partial playable |
| Interop byte transparency | **1024/1024 bytes** | All 256 values, no CRLF translation |

---

## Proven against real hardware

- **Both tracks capture non-silent audio**, with a working preflight that
  refuses rather than recording half a meeting.
- **Speaker attribution.** A recording with ten seconds of a live human voice on
  the microphone while the system track held digital silence attributed every
  line correctly. This was the design's headline claim and the last thing about
  it taken on trust.
- **The refusal to attribute.** The other half, and it took a real recording to
  see it: a one-source recording produced three lines all marked
  `Unattributed`, under a header explaining why, rather than crediting the room
  to the operator. Whisper's invention over trailing silence — "Thanks for
  watching!", a sign-off it had never heard — was withheld on a no-speech
  probability of 0.801. Both guards fired unprompted on the first real
  recording made on the platform.
- **Segment rotation** across boundaries on both tracks at different rates, with
  continuous joins.
- **Crash safety**, with `SIGKILL` mid-segment.
- **Delivery**, end to end against the live coordinator and drained back out of
  the receiving inbox intact.
- **The idle-endpoint gap.** A real standup went idle mid-meeting, producing
  10.7 s of gap-fill and firing the re-anchor guard twice. That guard was
  written for a case that could not be reproduced deliberately, and had never
  fired against real hardware until it happened by itself. It worked.
- **The whole pipeline on macOS**, from a real recording rather than a tone: 30
  seconds of speech, four segments, transcribed locally in 10 s, delivered to a
  session's inbox through the agent socket. Every stage, on the platform that
  had only ever been proven as far as capture.

  It found four bugs in twenty minutes and none had a test. Two were platform
  defaults from when only one machine could record — the manifest hardcoded
  `platform: "wsl/windows"`, so every Mac recording claimed to come from
  Windows, and the transcription device defaulted to `cuda`, which no Mac has
  and which fails only *after* the audio is safely captured. Two were speaker
  attribution: withheld lines kept their original speaker on a recording whose
  header said in capitals that it could not say who spoke, and the console
  tally counted with an else-branch, printing "0 you, 3 everyone else"
  immediately beneath that warning.

  All four were visible in output nobody had read, because until this point
  nothing had produced output on that machine worth reading. That is the
  argument for recording one rather than testing with tones.

## Still taken on trust

- ~~**A long meeting.**~~ **Proven.** A real 117-minute call: 23 and 24 segments
  rotating cleanly, both tracks finishing within 0.4 s of each other, 2.5 GB on
  disk against a predicted 1.33 GB/hour. Ctrl-C stopped it cleanly. The far end
  dropped out repeatedly while the other party rebooted, and the timeline placed
  everything correctly around the gaps.
- **Transcription on real meeting audio.** Verified against a synthetic voice
  with known ground truth. Crosstalk, accents and people talking over each other
  are untested.
- **Anything other than this machine.** One Windows host, through WSL, with one
  microphone and one output device.

---

## What has been learned the hard way

Each of these cost something to find and is written into the code or the docs so
it does not have to be found twice.

1. **A loopback stream delivers nothing while the render endpoint is *idle*** —
   not whenever the machine is silent. Once an application has opened it, silence
   arrives as real silent packets. Corrected after an earlier, stronger claim
   turned out to be wrong.
2. **Wall-clock jitter accumulates in one direction.** A packet behind the write
   head is appended, one ahead leaves a gap that is filled; both lengthen the
   file. Four-second segments came out 176403 frames instead of 176400 before
   the sample counter took over.
3. **Never hand a speech model silence.** Whisper invents, confidently, and the
   invention lands in the notes as something somebody said.
4. **Whisper anchors its first utterance at zero** when a file opens with
   silence — which the system track does in every recording.
5. **A capture that dies is not a capture that ended.** Mid-stream device
   failures used to exit zero and be recorded as clean stops.
6. **Ctrl-C signals the whole process group**, including the helper, which then
   died non-zero and reported a perfectly good recording as failed.
7. **Go's `flag` stops parsing at the first positional**, so `transcribe <id>
   --model small` silently used the default model.
8. **Pick an MSVC toolchain by completeness, not version.** The 2022 and 18
   installs here have a `vcvars64.bat` but not the `vcvarsall.bat` it calls.

---

## Testing

Every assertion in this project has been checked by deleting the code it tests
and confirming the test fails. That has caught four tests that passed for
reasons unrelated to the code they named — a length bound satisfied by a short
buffer, an absolute-path check whose fixture was already absolute, and two
others. It also caught a test that terminated the test runner by signalling its
own process.

The rule: **if the test setup could satisfy the assertion on its own, the test
proves nothing.**

---

## The first real meeting, and what it cost to learn

A two-hour call on 2026-08-25 was the first use in anger. It found more than
every deliberate test combined:

- `minutes record` never transcribed anything, because the automatic
  continuation was only wired into the detached supervisor.
- A transcription started by hand was invisible to `minutes list`, which
  reported `stopped` — indistinguishable from never having started.
- `minutes list` went ragged on a long meeting name.
- Transcription is **7.4x real time**, not the ~1x measured on short clips where
  model loading dominated. The documented figure was wrong by a factor of seven.
- **The recorder captured thirteen minutes of private household conversation**,
  including a child, while the other party rebooted — sitting in the middle of a
  work transcript with nothing to distinguish it. It was caught only because a
  human read the transcript before it was sent anywhere.

The last one is the one that matters, and it is the reason far-end silence is
now marked in both the readable transcript and the JSON.

## Built in response to that meeting

Everything the first real call exposed is closed:

| Found | Now |
|---|---|
| `record` never transcribed | Both paths share one continuation |
| A running transcription was invisible | State and pid while it works, progress every 30s |
| Transcription documented at ~1x | Measured at **7.4x**; corrected everywhere |
| The transcript could not be delivered without its private content | `deliver --notes`, and plain `deliver` refuses a flagged transcript |
| Thirteen minutes of a family in a work transcript | Far-end-silent stretches marked in both formats |
| A one-word echo attributed to you | Second suppression pass, by level rather than words |
| Only `minutes list` knew it was recording | Marker file plus notifications on start and stop |
| Nothing ever deleted anything | `minutes prune` with a policy, off unless configured |

## What is next

[gaps.md](gaps.md) has the full list with reasoning. In order:

1. **Process-specific loopback** — the last way for words nobody said to reach a
   transcript, since system-wide capture takes whatever else is playing.
2. **Say which lines were suppressed**, rather than only how many. Two passes can
   now drop a line and leave only a count behind.
3. **A desktop indicator on Windows**, where the meeting actually happens. The
   marker file and the notification help; neither is on screen.
4. **The consent dialog names the wrong program on macOS.** TCC records the
   audio-capture grant against the responsible process — whatever launched the
   helper — so `minutes-capture` appears nowhere in System Settings. It works;
   it discloses the wrong thing.
