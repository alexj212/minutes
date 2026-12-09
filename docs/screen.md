# Screen recording — plan

Status: **planned; S0 part 1 measured (2026-12-09), nothing of the feature built.** Decided 2026-12-09: capture **both** stills
of what was shown and a watchable video, of the **meeting window only**, on
**Windows first**. Anything marked *to measure* is a design assumption
until the spike (S0) has run on the target machine — on this project the parts
that were reasoned about rather than measured are the parts that turned out
wrong.

## What it is for

The audio already answers *what was said*. It cannot answer *what was on the
screen when it was said* — "this slide", "that line", "the number in the
corner" — and those are often where the decision is. So the deliverable is:

1. **Stills**, one per screen change, stamped on the audio's clock and
   referenced from the transcript, so the session writing the notes can look at
   what was shown at that moment. This is what makes the notes better.
2. **Video**, for watching a demo back. It is the archive, not the input to the
   notes.

Stills are built first because they improve every meeting's notes and cost tens
of megabytes; video costs an encoder and roughly a gigabyte an hour (*to
measure*).

## Decisions that follow from the project's existing rules

- **A separate helper process, not a mode of the audio helper.** Audio is the
  deliverable. A screen capture that fails — a window closed, a GPU driver
  reset — must cost the screen track and never the meeting's audio, and two
  processes is the only isolation that guarantees it.
- **The video stays a separate file, never muxed with the audio.** Mixing is
  irreversible, and the two audio tracks are what make speaker attribution free.
  A watchable file with sound is produced on demand (`ffmpeg` in WSL, which
  exists), from tracks that stay apart on disk.
- **One clock — measured.** Windows.Graphics.Capture stamps each frame with
  `SystemRelativeTime`, and S0 found it on the performance-counter clock that
  `GetBuffer` stamps audio with: every frame within ±15 ms of
  `QueryPerformanceCounter` read at arrival (see *S0 results*). So a still
  lands on the transcript by arithmetic, exactly as the two audio tracks do.
- **Window, not screen — like `--app`.** The meeting window is found from the
  same process `--app` already resolves, and capture **refuses** a name matching
  nothing or more than one window rather than quietly widening to the whole
  screen. Mis-targeting records the wrong thing, a failure nobody discovers
  until after the meeting.
- **Keep the yellow capture border.** Windows draws it around a captured
  window, and Windows 11 lets a program turn it off. Do not: recording is a
  trust matter here, and the border is a disclosure that is continuously true
  rather than periodically asserted, for free.
- **Crash cost stays seconds.** A plain MP4 killed mid-write has no index and
  does not play. Video segments are fragmented MP4 (or MPEG-TS), cut on the
  same 5-minute boundaries as the audio, so a `SIGKILL` leaves every completed
  segment and a playable partial — the property R2 proved for audio.

## Shape

```
minutes-screen.exe  (Windows, native, own process)
  Windows.Graphics.Capture on one HWND
    ├─ stills: downscale → compare with last emitted → emit when changed and
    │          then stable ~1.5 s (no mid-transition frames) → JPEG
    │          → framed stdout: new frame type STILL, new track 2 "screen",
    │            qpc100ns from SystemRelativeTime
    └─ video:  Media Foundation H.264 (hardware encoder) → fragmented MP4,
               written straight to the recording directory on /c/…
               → framed stdout reports each segment and its first frame's qpc
orchestrator (Go, WSL)
  stores stills/NNNN.jpg + manifest entries (qpc, offset, size, hash)
  transcript.txt gains markers:   [screen 00:12:03 → stills/0007.jpg]
  the brief tells the session the stills exist and where
```

Video does not go through the pipe: a 1080p window at any useful frame rate is
far more than interop should carry, and the helper can write `/c/...` directly.
Stills do, because they are small and need the orchestrator's manifest.

## What the screen track does NOT get to do

- **Stills and video are credential stores, more so than transcripts.** A
  screen shows tokens, connection strings and terminals in full, where a
  transcript only has what somebody read aloud. Same rules as transcripts:
  never in a git repository, notes in the repo and images never, and a
  delivery carries paths on this machine rather than the images themselves.
- **A failed screen track never fails the recording.** It is reported in the
  manifest as its own outcome (window closed, minimised, lost to a pop-out),
  the way a dead audio track is.

## Phases

| | What | Done when |
|---|---|---|
| **S0 — spike** | WGC capture of the real Teams, Zoom and browser windows on the target machine. Measure: is `SystemRelativeTime` on the audio's clock; what happens when the window is minimised, covered, moved to another monitor, or the share pops out into a new window; frame delivery when nothing changes; CPU/GPU cost while a call runs | a written measurement, in this file, replacing every *to measure* |
| **S1 — stills** | `minutes-screen.exe` emits change-stills; orchestrator stores them, adds them to the manifest and the transcript, and the brief points at them; `--screen` on `start`/`record` | a real meeting's notes cite a still that matches what was said |
| **S2 — video** | Media Foundation H.264 into fragmented-MP4 segments on the audio's boundaries; `minutes export ID` muxes video + both audio tracks into one file on demand | a `SIGKILL` mid-segment leaves completed segments and a playable partial; export plays in sync |
| **S3 — macOS** | ScreenCaptureKit, same shape. Needs the Screen Recording permission, which TCC will charge to the launcher as it does audio — see CLAUDE.md | proven on the physical Mac |

## S0 results — part 1, 2026-12-09

`native/windows/screenprobe.cpp` (built by `build-screenprobe.bat`) captures a
window it creates and repaints once a second, so change times are known. It
writes no pixels anywhere — each frame is read back, checksummed and dropped.
Windows 11 build 26300, RTX 2080 SUPER, SDK 10.0.26100.

| Question | Measured | Consequence |
|---|---|---|
| Same clock as audio? | **Yes.** Arrival QPC minus `SystemRelativeTime`: −14.4 to +1.8 ms over 20 frames, median about −9 ms. The stamp is DWM's composition time, up to one refresh *ahead* of arrival, not a different clock (QPC frequency 10 MHz, so the stamp is already in 100 ns units) | Stills are placed by arithmetic. Compared against QPC directly, not against a live audio packet — both are QPC by their documentation and by this project's protocol |
| Frames while nothing changes? | **None.** 10 idle seconds delivered 1 frame, the tail of the last repaint | Change detection is free for stills. Video must fill gaps itself (variable frame rate or repeated frames) — the same *idle is not silent* shape as loopback audio |
| Repaint → frame | median 26–30 ms; two outliers of 0.3 s and 1.0 s, not explained | Irrelevant at transcript resolution; outliers unexplained rather than ruled out |
| Minimised | **Silent.** 5 s minimised with content changing every second: 1 frame at the transition, then nothing, and no error. Restoring resumed delivery with no re-setup | Needs a *no frames for N seconds* report like `noAudio` — a minimised meeting window otherwise records nothing and says nothing |
| Window closed | `GraphicsCaptureItem.Closed` **fires**; no frames after | A closed window is detectable and reportable as its own outcome |
| Border | `IsBorderRequired` = 1 by default; left on | The disclosure is there without asking for it |
| Cost | Readback + checksum of a 626×353 frame: median 1.6 ms. Whole probe: 0.35 s CPU over 32 s | Cheap at this size. Not yet measured at 1920×1080 |

## S0 results — part 2 groundwork, 2026-12-09

The probe gained a real-window mode, `--app NAME [--seconds N] [--hwnd 0x…]`,
and was checked against a GPU-rendered Notepad window and against the
self-test's window captured from a second process. Still no pixels written.

| Question | Measured | Consequence |
|---|---|---|
| Capturing another process's window | Works. Notepad (GPU-rendered) came back **not black** at 1910×1134 | Encouraging for Teams/browser content, not proof of it |
| Choosing the window | `--app` refuses no match and more than one match (exit 2, candidates listed), same rule as audio `--app`; `--hwnd` picks | The refusal shape carries over as designed |
| Cost at full HD | Readback plus a full-resolution per-pixel comparison: **~7 ms** per frame | Cheap, because frames arrive only on change |
| Detecting a small change | **Two detectors failed first.** A per-cell *mean* difference missed one digit changing, and sampling every 4th pixel missed it too — a 1-pixel text stroke falls between samples. Counting cells where ≥2 pixels moved by >24 luma, at full resolution, caught all 9 of 9 | Stills must compare every pixel, or a line typed into shared code is invisible to them |
| Window closed | `Closed` fires **only if the capturing thread pumps messages.** The first real-window run slept on its main thread and never saw it; adding a message pump fixed it | The helper needs a message loop on the thread that created the item, or a closed meeting window goes unreported |
| Minimised | Delivered nothing, as in part 1, and reported **transient resizes** on minimise and restore (146×28 once, 626×360 another time), then a whole-window repaint on restore | Two signals for "minimised": no frames, and a resize to a title-bar size. The restore repaint reads as a large change and must not become a still |

### How to run part 2 in a meeting

```
native\windows\build-screenprobe.bat         # from cmd.exe, or via WSL interop
dist/minutes-screenprobe.exe --app ms-teams --seconds 180
```

`ms-teams` for the new Teams, `Zoom` for Zoom; a browser has many windows and
will be refused with a list — rerun with `--hwnd` for the meeting tab's window.
Best run while somebody shares a screen and changes slides at least twice, with
camera tiles visible. It prints counts and a 16×9 map of where the window
changed; it writes nothing to disk.

### Still to measure (S0 part 2 — needs a real meeting window open)

- **Participants' camera tiles.** A Teams or Zoom window with live video
  changes every frame, so *content changed* fires continuously and a naive
  detector saves a still per frame. Telling a slide change from camera motion
  is the real design risk for stills, and only a real meeting window shows how
  big it is.
- Teams/Zoom/browser windows specifically: GPU-rendered content comes back
  intact or black; what a share popping out into its own window does.
- Readback cost at full HD; encoder cost and disk per hour for video; GPU load
  during a live call.

## Questions

- **Other people's faces — decided 2026-12-09: opt-in.** The meeting window
  shows participants' video, so stills and video capture them. Screen capture
  happens only when `--screen` is given for that recording, never by default,
  and the notes' disclosure says the screen was recorded.
- **Retention — decided 2026-12-09: same as audio.** Video follows the
  existing retention policy rather than a second one. Revisit only if the disk
  use measured in S0 makes that untenable.
- **Which window, when the share pops out.** Teams can move a screen share into
  its own window mid-meeting. Whether to follow it or stop and report is a
  design question S0 answers with evidence, not now.
