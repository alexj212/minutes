package deliver

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/transcript"
)

// inlineLimit is how much transcript is put in the message body rather than
// left on disk to be read.
//
// A short meeting arrives whole, which saves the receiving session a round
// trip. A long one does not, because filling a session's context with ninety
// minutes of dialogue costs it the room it needs to do the actual work. The
// path is always given, and the reader is on the same machine.
const inlineLimit = 24 << 10

// Notes is a summary somebody has already written, sent instead of the
// transcript.
//
// This exists because of a meeting that could not be delivered at all. The
// transcript contained thirteen minutes of private household conversation
// captured while the other party rebooted, and everything this package could
// send carried the transcript with it — inlined, or as a path to a file on the
// same machine as the reader. The only way to hand the notes over was to write
// them by hand and send them out of band, which is a gap in the tool rather
// than a workflow.
type Notes struct {
	Recording *manifest.Manifest
	Text      string
}

// Title is the one line an inbox listing shows.
func (n Notes) Title() string {
	what := n.Recording.Name
	if what == "" {
		what = n.Recording.ID
	}
	return fmt.Sprintf("Meeting notes: %s", what)
}

// Body is the notes, with just enough provenance to be trusted, and
// deliberately no transcript and no path to one.
func (n Notes) Body() string {
	m := n.Recording
	var s strings.Builder
	fmt.Fprintf(&s, "Notes from a meeting on %s, lasting %s.\n",
		m.StartedAt.Format("2006-01-02 15:04 MST"), duration(m.Duration()))
	s.WriteString("**The meeting was recorded and transcribed.**\n\n")
	s.WriteString("These are notes only. The transcript is not included and its location is " +
		"not given: a recording is of the room and not only of the meeting, and what is " +
		"safe to summarise is not always safe to hand over whole.\n\n---\n\n")
	s.WriteString(n.Text)
	return s.String()
}

// NotifyBody is the short form a human sees.
func (n Notes) NotifyBody() string {
	what := n.Recording.Name
	if what == "" {
		what = n.Recording.ID
	}
	return fmt.Sprintf("%s — %s. Notes delivered.", what, duration(n.Recording.Duration()))
}

// Brief is what a session is given to work from.
//
// The worker does not summarise. What matters in a meeting, and which project
// it belongs to, are judgments — and a session driven by a person is where
// those are made. This assembles the material and states the ask.
type Brief struct {
	Recording  *manifest.Manifest
	Transcript *transcript.Transcript
}

// Title is the one line an inbox listing shows.
func (b Brief) Title() string {
	what := b.Recording.Name
	if what == "" {
		what = b.Recording.ID
	}
	return fmt.Sprintf("Meeting notes needed: %s", what)
}

// Body is the message a session receives.
func (b Brief) Body() string {
	m, t := b.Recording, b.Transcript
	var s strings.Builder

	if imp := m.Imported; imp != nil {
		what := "another device"
		if imp.Wearable {
			what = "a body-worn device"
		}
		fmt.Fprintf(&s, "A recording made by %s was imported here and transcribed. It needs notes.\n\n", what)
	} else {
		fmt.Fprintf(&s, "A meeting was recorded on this machine and transcribed. It needs notes.\n\n")
	}

	fmt.Fprintf(&s, "## What happened\n\n")
	if m.Name != "" {
		fmt.Fprintf(&s, "- **%s**\n", m.Name)
	}
	fmt.Fprintf(&s, "- Started %s, ran %s\n", m.StartedAt.Format("2006-01-02 15:04 MST"), duration(m.Duration()))
	// The brief is read by a session that writes notes from it, so a false
	// attribution split here is worse than the same mistake on a console: prose
	// asserting "0 yours, 3 everyone else's" carries no field a reader can check
	// it against. When the recording cannot say who spoke, say that instead.
	if t.Unattributed {
		fmt.Fprintf(&s, "- %d lines, **none of them attributed** — this recording captured only one "+
			"source, so it cannot say who spoke. Do not credit anybody in the notes.\n", len(t.Lines))
	} else {
		c := transcript.Count(t.Lines)
		fmt.Fprintf(&s, "- %d lines: %d yours, %d everyone else's%s\n", len(t.Lines), c.You, c.Others,
			map[bool]string{true: fmt.Sprintf(", %d unattributed", c.Unattributed)}[c.Unattributed > 0])
	}
	for _, tr := range m.Tracks {
		fmt.Fprintf(&s, "- %s track: %s, %s\n", tr.Name, tr.Device, tr.LevelText())
	}
	fmt.Fprintf(&s, "- Transcribed by %s; the audio %s this machine\n",
		t.Backend, map[bool]string{true: "**was sent off**", false: "stayed on"}[t.AudioLeftMachine])
	if imp := m.Imported; imp != nil {
		// The start time is the epoch every transcript time is measured from,
		// and here it came from somebody else's clock.
		clock := "the device did not know the time, so it is a guess"
		switch imp.TimeSource {
		case "network", "iphone":
			clock = "from the device clock, set by " + imp.TimeSource
			if imp.TimeSyncAgeSeconds != nil {
				clock += fmt.Sprintf(" %s before recording", duration(*imp.TimeSyncAgeSeconds))
			}
		case "file":
			clock = "no start time came with the audio; this is the file's modification time"
		}
		fmt.Fprintf(&s, "- Start time: %s\n", clock)
		if imp.Wearable {
			fmt.Fprintf(&s, "- **Recorded by a body-worn device.** The people near it did not join a call "+
				"and may not have known they were recorded. A person read this transcript before it was sent.\n")
		}
	}
	if len(m.Bookmarks) > 0 {
		marks := make([]string, len(m.Bookmarks))
		for i, b := range m.Bookmarks {
			marks[i] = clockAt(b)
		}
		fmt.Fprintf(&s, "- Bookmarked while recording at %s: somebody marked these moments as mattering\n",
			strings.Join(marks, ", "))
	}
	// Stated before the ask, not among the details. A session writing notes from
	// a half-recorded meeting has to know it is half a meeting.
	if t.MicrophoneLost {
		fmt.Fprintf(&s, "- **Nothing was captured from the microphone.** Everything the operator "+
			"said is absent. The speaker labels are correct — what is here really was the "+
			"other side — but this is one half of a conversation. Say so in the notes, and "+
			"do not record the operator as having been silent.\n")
	}
	// Before the attribution notes, because it changes what the transcript IS
	// rather than how good its labels are. A gap reads as people saying
	// nothing, and a summariser has no way to tell that apart from a recorder
	// that was switched off.
	for _, p := range m.Pauses {
		if p.Seconds > 0 {
			fmt.Fprintf(&s, "- **Recording stopped for %s** at %s and was restarted: %s. "+
				"That stretch is silence in the audio because nothing was captured, "+
				"not because nobody spoke. Do not treat it as a lull in the meeting.\n",
				duration(p.Seconds), clockAt(p.AtSeconds), p.Reason)
		} else {
			fmt.Fprintf(&s, "- **Recording stopped at %s and was never restarted**: %s. "+
				"Anything after that point is missing from this transcript.\n",
				clockAt(p.AtSeconds), p.Reason)
		}
	}
	if t.BleedSuppressed > 0 {
		fmt.Fprintf(&s, "- %d microphone line(s) were dropped as echoes of the system track: "+
			"this meeting played through speakers rather than headphones, so the microphone also heard "+
			"the far end. Attribution is otherwise exact — your track is you, the other track is everyone else.\n",
			t.BleedSuppressed)
	}

	fmt.Fprintf(&s, "\n## What is being asked\n\n")
	s.WriteString("1. Write the notes: **decisions**, **action items** with owners, and **open questions**.\n")
	s.WriteString("2. File them wherever they belong in your project. That judgment is yours; " +
		"the recorder deliberately does not make it.\n")
	if m.Imported != nil && m.Imported.Wearable {
		s.WriteString("3. **Say in the notes that this was recorded by a wearable device.** People near " +
			"it did not see a recording notice; that is a trust matter and in some places a legal one.\n")
	} else {
		s.WriteString("3. **Say in the notes that the meeting was recorded.** Recording is a trust matter " +
			"and in some places a legal one, so it should be stated rather than left to be discovered.\n")
	}

	// Absolute, always. The reader is a different process with its own working
	// directory, so a relative path here is a path to nothing.
	fmt.Fprintf(&s, "\n## Where things are\n\n")
	fmt.Fprintf(&s, "- transcript: `%s`\n", abs(m.Dir(), transcript.TextName))
	fmt.Fprintf(&s, "- structured: `%s`\n", abs(m.Dir(), transcript.JSONName))
	fmt.Fprintf(&s, "- manifest:   `%s`\n", abs(m.Dir(), manifest.Name))
	fmt.Fprintf(&s, "- audio:      `%s`\n", abs(m.Dir()))

	text := t.Text()
	if len(text) <= inlineLimit {
		fmt.Fprintf(&s, "\n## Transcript\n\n```\n%s```\n", text)
	} else {
		fmt.Fprintf(&s, "\n## Transcript\n\nToo long to inline (%d KB). Read it from the path above.\n", len(text)>>10)
	}
	return s.String()
}

// NotifyBody is the short form a human sees.
func (b Brief) NotifyBody() string {
	what := b.Recording.Name
	if what == "" {
		what = b.Recording.ID
	}
	return fmt.Sprintf("%s — %s, %d lines transcribed. Notes requested.",
		what, duration(b.Recording.Duration()), len(b.Transcript.Lines))
}

// abs joins the parts and makes the result absolute, falling back to the
// relative form if the working directory cannot be determined — a wrong-looking
// path is better than an empty one.
func abs(parts ...string) string {
	joined := filepath.Join(parts...)
	if out, err := filepath.Abs(joined); err == nil {
		return out
	}
	return joined
}

// clockAt is an offset into the recording as mm:ss, matching the transcript's
// own stamps so a reader can find the spot.
func clockAt(seconds float64) string {
	t := int(seconds + 0.5)
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, (t%3600)/60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

func duration(seconds float64) string {
	d := time.Duration(seconds * float64(time.Second))
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}
