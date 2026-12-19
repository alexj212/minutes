// Package manifest is the record of what a recording actually produced.
//
// Audio lives on disk as ordinary WAV files and the metadata lives here, in a
// sidecar JSON beside them. Not in a database: a database gets copied by every
// backup, and an hour of stereo audio is hundreds of megabytes that would then
// be copied nightly, forever. This follows shabadoo's hub/release.go, for the
// same reason.
//
// The manifest always describes what is on disk, including the segment
// currently being written. A manifest that only listed finished segments would
// make a crashed recording look emptier than it is, and the files left over
// would look like litter rather than data.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Name is the manifest's filename inside a recording directory.
const Name = "manifest.json"

// Version is the manifest schema version. It exists so a later phase can read
// a recording made by this one.
const Version = 1

// State is where a recording is in its life.
type State string

const (
	// StateRecording means a supervisor is running and writing to this
	// directory. It is also the honest answer to "is this machine recording
	// right now".
	StateRecording State = "recording"
	// StateTranscribing means capture has finished and the supervisor is still
	// working. The audio is complete and safe at this point; only the
	// transcript is outstanding.
	StateTranscribing State = "transcribing"
	StateStopped      State = "stopped"
	// StateFailed means the recording ended for a reason other than being
	// asked to. Whatever segments completed are still listed and still good.
	StateFailed State = "failed"
)

// Segment is one chunk of one track.
type Segment struct {
	Index int    `json:"index"`
	File  string `json:"file"`
	// StartSeconds is this segment's offset from the recording epoch. Segment
	// k of every track covers the same wall-clock window, which is what lets a
	// later phase merge two transcripts without re-aligning them.
	StartSeconds    float64 `json:"startSeconds"`
	DurationSeconds float64 `json:"durationSeconds"`
	Frames          uint64  `json:"frames"`
	// PaddedFrames is how much of this segment is gap-fill rather than captured
	// audio. On the system track it is the measure of how long nothing was
	// playing.
	PaddedFrames uint64  `json:"paddedFrames"`
	PeakDBFS     float64 `json:"peakDBFS"`
	// Constant means every sample in this segment is the same value.
	//
	// The question is "is this signal constant", never "is this signal quiet".
	// A real microphone in a silent room gives a mean far below its max because
	// a room is not constant — preamp noise, thermal noise, room tone. A signal
	// with no variation at all is a denied permission, a mute switch, a dead
	// cable, or a device that vanished. None of those is a quiet room, and a
	// loudness threshold cannot tell them apart from one.
	//
	// Categorical rather than a threshold, which is what makes it safe to act
	// on: quiet is a number somebody has to defend, constant is not.
	//
	// Found because a denied microphone on macOS opens, starts, reports its
	// format, and hands over zeros — so preflight passed and a real meeting
	// recorded the far end and none of the operator. The signature came from
	// the mac core session reading the WAV, which is why it is stored here: it
	// survives the recording and can be checked afterwards on another machine.
	Constant bool `json:"constant,omitempty"`
	Packets  int  `json:"packets"`
	// Complete is false while a segment is still being written. A false here
	// with no supervisor running means the recording was interrupted, and the
	// file is still playable up to the last header flush.
	Complete bool   `json:"complete"`
	Size     int64  `json:"size,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

// Track is one side of the meeting.
type Track struct {
	// Name is "mic" or "system". They are never mixed.
	Name       string    `json:"name"`
	Device     string    `json:"device"`
	SampleRate int       `json:"sampleRate"`
	Channels   int       `json:"channels"`
	Segments   []Segment `json:"segments"`
	// Reanchors counts how often this track's device clock disagreed with the
	// wall clock by more than jitter. Non-zero means the timeline was rebuilt
	// mid-recording, which a phase merging transcripts should know.
	//
	// Always written, never omitted. On a diagnostic field, absent and zero
	// mean different things — "measured, and it never happened" against "not
	// measured, or no longer reported" — and a reader cannot tell them apart
	// from a field that vanishes when it is zero.
	Reanchors int `json:"reanchors"`
}

// Duration is how far this track's segments reach.
//
// Falls back to the frame count when a segment carries no duration of its own.
// Returning a length shorter than the audio actually present is worse than
// returning nothing: anything that clamps to this would silently truncate.
func (t Track) Duration() float64 {
	var end float64
	for _, s := range t.Segments {
		length := s.DurationSeconds
		if length == 0 && s.Frames > 0 && t.SampleRate > 0 {
			length = float64(s.Frames) / float64(t.SampleRate)
		}
		if e := s.StartSeconds + length; e > end {
			end = e
		}
	}
	return end
}

// PeakDBFS is the loudest point across the track's segments.
// silentDBFS is the sentinel a segment carries when there was no signal to
// measure. It matches internal/segment, and is duplicated rather than imported
// because manifest must not depend on the writer.
const silentDBFS = -999.0

func (t Track) PeakDBFS() float64 {
	peak := -999.0
	for _, s := range t.Segments {
		if s.PeakDBFS > peak {
			peak = s.PeakDBFS
		}
	}
	return peak
}

// Started reports whether any audio has been written to this track yet. A
// recording still in its first moments has segments but no samples, and
// judging it silent then would be a false alarm rather than a finding.
func (t Track) Started() bool {
	for _, s := range t.Segments {
		if s.Frames > 0 {
			return true
		}
	}
	return false
}

// speechFloorDBFS is the peak below which a track holds no speech, whatever
// else it holds.
//
// Speech peaks between about -6 and -20 dBFS. A microphone that was muted, at
// the wrong gain, or simply not the device in use sits far below that: measured
// on a real recording, -55.7 dBFS, which is not silence by any digital
// definition and is still nothing anybody said.
//
// The gap matters because a track above the digital-silence floor gets
// transcribed, and a speech model given inaudible audio invents.
const speechFloorDBFS = -40

// CarriesSpeech reports whether anything on this track is loud enough to be
// somebody talking.
func (t Track) CarriesSpeech() bool { return t.PeakDBFS() > speechFloorDBFS }

// Silent reports a track that carries no signal. This is the failure the whole
// design exists to catch, so it is asked of every recording rather than left
// for somebody to notice.
func (t Track) Silent() bool { return t.PeakDBFS() <= -90 }

// Constant reports whether every segment of this track carries an unvarying
// signal — the signature of a denied, muted, or disconnected device rather than
// a quiet one.
func (t Track) Constant() bool {
	if len(t.Segments) == 0 {
		return false
	}
	for _, s := range t.Segments {
		if s.Frames > 0 && !s.Constant {
			return false
		}
	}
	return true
}

// LevelText is the peak, written for a person.
//
// -999 is a sentinel meaning "no signal", and it was being printed as
// "-999.0 dBFS" — a value that means *not measured*, formatted in the units of
// measurements. Somebody skimming that files the microphone under "turned
// down" and carries on, which is precisely what happened: a brief reporting a
// null microphone reached a session as "peak -999.0 dBFS".
//
// Same shape as `waiting` existing rather than collapsing into `error`, and as
// Reanchors always being written so absent and zero stay distinguishable. A
// value that means "there was nothing to measure" must not wear the clothes of
// a measurement.
func (t Track) LevelText() string {
	if t.Constant() {
		return "NO SIGNAL (every sample identical — denied, muted, or disconnected)"
	}
	if p := t.PeakDBFS(); p <= silentDBFS {
		return "no signal"
	}
	return fmt.Sprintf("peak %.1f dBFS", t.PeakDBFS())
}

// Manifest is one recording.
type Manifest struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	State   State  `json:"state"`

	StartedAt time.Time  `json:"startedAt"`
	StoppedAt *time.Time `json:"stoppedAt,omitempty"`

	Host     string `json:"host"`
	Platform string `json:"platform"`

	// SegmentSeconds is the chunk length. Chunking bounds what a crash costs.
	SegmentSeconds float64 `json:"segmentSeconds"`
	// EpochQPC100ns is the instant every track calls zero, taken from the
	// clock both capture streams are stamped with.
	EpochQPC100ns uint64 `json:"epochQPC100ns"`
	// Pauses are stretches where the recording stopped itself on silence. The
	// audio for them is padded silence, indistinguishable from a meeting nobody
	// spoke in unless this says otherwise.
	Pauses []Pause `json:"pauses,omitempty"`

	Tracks []Track `json:"tracks"`

	// Recorded is always true and is written so the fact survives into whatever
	// reads this later. Recording is a trust matter and in some places a legal
	// one, so a summary built from this manifest can say the meeting was
	// recorded without having to infer it.
	Recorded bool `json:"recorded"`

	// Transcript records that this recording has been transcribed, and how.
	Transcript *TranscriptRecord `json:"transcript,omitempty"`
	// TranscribeFailed records an automatic transcription that did not produce
	// a transcript. Cleared when one finally does.
	TranscribeFailed *TranscribeFailure `json:"transcribeFailed,omitempty"`

	// App names the process captured instead of the whole machine, if one was
	// targeted. Empty means system-wide, which takes everything that played.
	App string `json:"app,omitempty"`

	// IntendedFor is where this meeting's notes are meant to go, named when the
	// recording started. Captured then because that is when somebody knows what
	// the meeting is about; two hours later the context has drained away.
	IntendedFor string `json:"intendedFor,omitempty"`

	// Delivery records that the notes were handed to a session. Kept so that
	// "did I send this one?" is answerable from the recording rather than from
	// memory.
	Delivery *DeliveryRecord `json:"delivery,omitempty"`
	// DeliveryHeld is why an automatic delivery did not happen. See
	// SetDeliveryHeld: a held brief and one nobody attempted looked
	// identical in `minutes list`, which is where people look.
	DeliveryHeld string `json:"deliveryHeld,omitempty"`

	// Imported says this recording was not captured here: another device made
	// it and `minutes import` brought it in. Nil for everything captured on
	// this machine. Its presence is what keeps an import from being delivered
	// by anything but a person who has read it.
	Imported *ImportRecord `json:"imported,omitempty"`
	// Bookmarks are moments somebody marked while recording, in seconds from
	// the start. Only imports carry them today.
	Bookmarks []float64 `json:"bookmarks,omitempty"`

	// Error explains a failed state.
	Error string `json:"error,omitempty"`

	mu  sync.Mutex
	dir string
}

// New creates a manifest for a recording directory.
func New(dir, id, name string, segmentSeconds float64) *Manifest {
	host, _ := os.Hostname()
	return &Manifest{
		Version:        Version,
		ID:             id,
		Name:           name,
		State:          StateRecording,
		StartedAt:      time.Now(),
		Host:           host,
		Platform:       platform(),
		SegmentSeconds: segmentSeconds,
		Recorded:       true,
		dir:            dir,
	}
}

// platform records what actually produced the recording.
//
// It was hardcoded to "wsl/windows" while that was the only thing that could
// record, and it stayed hardcoded after macOS could — so every recording made
// on a Mac claimed to have come from Windows. Found by reading the manifest of
// the first real meeting recorded on one.
//
// A manifest is the record of provenance. A field that describes the machine
// is worse than absent when it is confidently wrong, because nothing
// downstream has any reason to doubt it.
func platform() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "macos"
	case "linux":
		// The orchestrator runs in WSL and drives a helper across interop, so
		// on this kernel the recording really is Windows audio even though the
		// process is Linux. A native Linux host cannot record at all yet, so
		// there is no third case to get wrong.
		if isWSL() {
			return "wsl/windows"
		}
		return "linux"
	}
	return runtime.GOOS
}

// isWSL reports whether this is a WSL kernel.
//
// Duplicated from internal/preflight rather than imported, because manifest is
// the lower-level package and importing upward would invert the dependency.
func isWSL() bool {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return false
	}
	s := strings.ToLower(string(b))
	return strings.Contains(s, "microsoft") || strings.Contains(s, "wsl")
}

// Dir is the directory this manifest describes.
func (m *Manifest) Dir() string { return m.dir }

// Load reads the manifest in dir.
func Load(dir string) (*Manifest, error) {
	body, err := os.ReadFile(filepath.Join(dir, Name))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("manifest in %s is unreadable: %w", dir, err)
	}
	m.dir = dir
	return &m, nil
}

// Save writes the manifest atomically.
//
// Written to a temporary file and renamed, so a crash during the write leaves
// the previous manifest intact rather than a half-written one. The manifest is
// the only thing that says what the WAV files beside it are.
func (m *Manifest) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveLocked()
}

func (m *Manifest) saveLocked() error {
	body, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	tmp := filepath.Join(m.dir, ".manifest.tmp")
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.dir, Name))
}

// track returns the entry for name, creating it if absent. Caller holds mu.
func (m *Manifest) trackLocked(name string) *Track {
	for i := range m.Tracks {
		if m.Tracks[i].Name == name {
			return &m.Tracks[i]
		}
	}
	m.Tracks = append(m.Tracks, Track{Name: name})
	return &m.Tracks[len(m.Tracks)-1]
}

// SetTrack records a track's format, and saves.
func (m *Manifest) SetTrack(name, device string, sampleRate, channels int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.trackLocked(name)
	t.Device = device
	t.SampleRate = sampleRate
	t.Channels = channels
	return m.saveLocked()
}

// Pause is a stretch where the recording stopped itself and was resumed.
//
// Recorded because the audio alone cannot say it. The gap is padded silence and
// looks exactly like a meeting nobody spoke in, so a transcript with a
// ten-minute hole would otherwise read as ten minutes of people saying nothing
// — and the session writing the notes has no way to tell those apart.
type Pause struct {
	AtSeconds float64 `json:"atSeconds"`
	// Seconds is how long the recording was stopped. Zero means it was stopped
	// and never resumed.
	Seconds float64 `json:"seconds,omitempty"`
	Reason  string  `json:"reason"`
}

// AddPause records that the recording stopped itself, and returns its index so
// the resume can close it.
func (m *Manifest) AddPause(at float64, reason string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Pauses = append(m.Pauses, Pause{AtSeconds: at, Reason: reason})
	return len(m.Pauses) - 1, m.saveLocked()
}

// ClosePause records how long a pause lasted.
func (m *Manifest) ClosePause(i int, seconds float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.Pauses) {
		return nil
	}
	m.Pauses[i].Seconds = seconds
	return m.saveLocked()
}

// FindSegment returns a track's segment at an index, and whether there was one.
//
// The bool is the point: an absent segment and a zero-valued one are different
// answers, and a resuming writer that read the second as the first would merge
// a measured-looking zero peak over a segment holding speech.
func (m *Manifest) FindSegment(track string, index int) (Segment, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.trackLocked(track)
	for _, seg := range t.Segments {
		if seg.Index == index {
			return seg, true
		}
	}
	return Segment{}, false
}

// PutSegment inserts or replaces a segment, and saves.
//
// Called once when a segment opens, so an interrupted recording still lists the
// file it was writing, and once when it closes with the final sizes.
func (m *Manifest) PutSegment(track string, seg Segment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.trackLocked(track)
	for i := range t.Segments {
		if t.Segments[i].Index == seg.Index {
			t.Segments[i] = seg
			return m.saveLocked()
		}
	}
	t.Segments = append(t.Segments, seg)
	return m.saveLocked()
}

// TranscriptRecord is how a recording's transcript was produced.
//
// AudioLeftMachine is the part worth keeping: whether a given meeting was sent
// to a third party is a question somebody may have to answer later, possibly to
// somebody else, and memory is not an acceptable source for it.
type TranscriptRecord struct {
	Backend          string    `json:"backend"`
	AudioLeftMachine bool      `json:"audioLeftMachine"`
	CreatedAt        time.Time `json:"createdAt"`
	Lines            int       `json:"lines"`
	File             string    `json:"file"`
}

// TranscribeFailure is why an automatic transcription produced no transcript.
//
// A pointer, so nil means "nothing recorded" rather than a zero-valued failure
// that reads as one. Without this the TRANSCRIPT column showed "—" for three
// different things — never attempted, attempted and failed, and in progress —
// and the operator could not tell a queued transcript from one that was never
// going to arrive. Reported by the wsl session after a 67-minute meeting sat
// un-transcribed for half an hour with nothing anywhere saying why.
type TranscribeFailure struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// DeliveryRecord is where a recording's notes were sent.
type DeliveryRecord struct {
	To string    `json:"to"`
	At time.Time `json:"at"`
	// Degraded means the agent was unreachable and the brief was written to
	// disk instead. It is not the same as delivered, and should not look it.
	Degraded bool `json:"degraded,omitempty"`
}

// ImportRecord is where an imported recording came from.
//
// Location is deliberately not a field. A device may send one, and the file it
// came in is kept beside the audio, but nothing that travels — this manifest,
// the transcript, the brief — carries where somebody was standing.
type ImportRecord struct {
	// Source is the file that was imported, and SHA256 its hash.
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
	// Device is the recording's id on the device that made it.
	Device string `json:"device,omitempty"`
	// Wearable means a body-worn device: the people near it did not join a
	// call and see a recording notice.
	Wearable bool `json:"wearable,omitempty"`
	// TimeSource is how the device knew the time StartedAt is taken from:
	// "network", "iphone", "unknown", or "file" when no start time came with
	// the audio and the file's modification time stood in.
	TimeSource string `json:"timeSource"`
	// TimeSyncAgeSeconds is how long before the recording the device's clock
	// was last set. Nil is not known, which is not the same as zero.
	TimeSyncAgeSeconds *float64 `json:"timeSyncAgeSeconds,omitempty"`
	// MetaFile is the device's own details file, copied beside the audio and
	// otherwise unread.
	MetaFile string    `json:"metaFile,omitempty"`
	At       time.Time `json:"at"`
}

// SetTranscribeFailed records that an automatic transcription did not produce a
// transcript, so `minutes list` can say so.
func (m *Manifest) SetTranscribeFailed(reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.TranscribeFailed = &TranscribeFailure{At: now, Reason: reason}
	return m.saveLocked()
}

// SetDeliveryHeld records why an automatic delivery did not happen.
//
// Automatic delivery declines for several good reasons — a destination that is
// not this machine's own session, a track carrying no signal, stretches where
// the far end was silent — and each one used to be written only to
// `recorder.log`, which nobody opens. `minutes list` then printed a bare "—" in
// the DELIVERED column, so **a brief deliberately held with a reason and one
// that was never attempted looked identical in the one place people look.**
//
// Reported by the devops session, who worked out from the skill text that a
// non-core destination would silently store, while a 97-minute meeting with the
// founder was mid-transcription and about to do exactly that.
//
// The empty string means no hold was recorded, which is not the same as a hold
// with no reason: a hold always carries one, because a reason nobody can read
// is the defect being fixed.
func (m *Manifest) SetDeliveryHeld(reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.DeliveryHeld = reason
	return m.saveLocked()
}

// SetState moves the recording to a new state, and saves.
func (m *Manifest) SetState(st State) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.State = st
	return m.saveLocked()
}

// SetIntendedFor records where the notes are meant to go, and saves.
func (m *Manifest) SetIntendedFor(to string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.IntendedFor = to
	return m.saveLocked()
}

// SetDelivery records where the notes went, and saves.
func (m *Manifest) SetDelivery(r DeliveryRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Delivery = &r
	return m.saveLocked()
}

// SetTranscript records a completed transcription, and saves.
func (m *Manifest) SetTranscript(r TranscriptRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Transcript = &r
	// A transcript that now exists settles the question, so an earlier failure
	// stops being reported. Leaving it would make `minutes list` keep saying
	// FAILED about a recording that has a transcript sitting next to it.
	m.TranscribeFailed = nil
	return m.saveLocked()
}

// SetReanchors records that a track's timeline was rebuilt, and saves.
func (m *Manifest) SetReanchors(track string, n int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trackLocked(track).Reanchors = n
	return m.saveLocked()
}

// Finish marks the recording ended and saves. A non-nil err records why.
func (m *Manifest) Finish(err error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.StoppedAt = &now
	if err != nil {
		m.State = StateFailed
		m.Error = err.Error()
	} else {
		m.State = StateStopped
	}
	return m.saveLocked()
}

// SetEpoch records the shared clock's zero, and saves.
func (m *Manifest) SetEpoch(qpc100ns uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.EpochQPC100ns = qpc100ns
	return m.saveLocked()
}

// Duration is the length of the recording, taken from the longest track.
func (m *Manifest) Duration() float64 {
	var d float64
	for _, t := range m.Tracks {
		if td := t.Duration(); td > d {
			d = td
		}
	}
	return d
}

// HashFile returns the SHA-256 and size of a file.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
