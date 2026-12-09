package transcript

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/transcribe"
)

// seal marks every segment closed and hashed, as the segment writer does when
// it rotates past one.
func seal(t *testing.T, m *manifest.Manifest) {
	t.Helper()
	for _, track := range m.Tracks {
		for _, seg := range track.Segments {
			sum, size, err := manifest.HashFile(filepath.Join(m.Dir(), seg.File))
			if err != nil {
				t.Fatal(err)
			}
			seg.SHA256, seg.Size, seg.Complete = sum, size, true
			if err := m.PutSegment(track.Name, seg); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func cacheFixture(t *testing.T) *manifest.Manifest {
	t.Helper()
	m := buildFixtureWithSilence(t, map[string][]manifest.Segment{
		"mic":    {{Index: 0, File: "mic-000.wav", StartSeconds: 0, Frames: 1, PeakDBFS: -8}},
		"system": {{Index: 0, File: "system-000.wav", StartSeconds: 0, Frames: 1, PeakDBFS: -8}},
	}, map[string]float64{"system-000.wav": 2})
	seal(t, m)
	return m
}

func cannedFake() *fakeTranscriber {
	return &fakeTranscriber{byFile: map[string][]transcribe.Utterance{
		"mic-000.wav":    {{Start: 0.5, End: 1, Text: "my point"}},
		"system-000.wav": {{Start: 0.1, End: 0.9, Text: "their point"}},
	}}
}

// The whole claim: a transcript assembled from segments transcribed during the
// meeting is the one a single batch after stop produces — and the model is not
// asked again. Both halves, because a cache that never hits passes the first
// and a cache that serves the wrong offsets passes the second.
func TestPrefetchedTranscriptMatchesOneBuiltAfterStop(t *testing.T) {
	cold := cacheFixture(t)
	want, err := Build(context.Background(), cold, cannedFake(), nil)
	if err != nil {
		t.Fatal(err)
	}

	warm := cacheFixture(t)
	early := cannedFake()
	n, err := Prefetch(context.Background(), warm, early)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("Prefetch transcribed %d segments, want 2", n)
	}
	late := cannedFake()
	got, err := Build(context.Background(), warm, late, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(late.asked) != 0 {
		t.Errorf("Build asked the model about %v, which Prefetch had already done", late.asked)
	}
	if !reflect.DeepEqual(got.Lines, want.Lines) {
		t.Errorf("cached lines differ from a cold build:\n got %+v\nwant %+v", got.Lines, want.Lines)
	}
	// The trimmed offset is the part of a cache entry easiest to lose: the
	// system segment opens with two seconds of silence.
	for _, l := range got.Lines {
		if l.Track == "system" && l.Start < 2 {
			t.Errorf("system line at %.2fs: the trimmed leading silence was not carried through the cache", l.Start)
		}
	}
}

// A resume appends to the segment it left, so the file changes under the same
// name. The cache must stop answering for it.
func TestResumedSegmentIsTranscribedAgain(t *testing.T) {
	m := cacheFixture(t)
	if _, err := Prefetch(context.Background(), m, cannedFake()); err != nil {
		t.Fatal(err)
	}
	writeWAV(t, filepath.Join(m.Dir(), "mic-000.wav"), 48000, 2, 1)
	seal(t, m)

	late := cannedFake()
	if _, err := Build(context.Background(), m, late, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(late.asked, []string{"mic-000.wav"}) {
		t.Errorf("model asked about %v, want only the changed mic-000.wav", late.asked)
	}
}

// A segment still being written has no hash and its text is not final.
func TestPrefetchLeavesOpenSegmentsAlone(t *testing.T) {
	m := buildFixture(t, map[string][]manifest.Segment{
		"mic": {{Index: 0, File: "mic-000.wav", Frames: 1, PeakDBFS: -8}},
	})
	fake := cannedFake()
	n, err := Prefetch(context.Background(), m, fake)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(fake.asked) != 0 {
		t.Errorf("Prefetch transcribed %v from a segment that is still open", fake.asked)
	}
	if _, err := os.Stat(filepath.Join(m.Dir(), CacheDir)); !os.IsNotExist(err) {
		t.Errorf("cache directory exists after transcribing nothing: %v", err)
	}
}

// Changing the model must not serve the old model's words.
func TestCacheIsPerBackend(t *testing.T) {
	m := cacheFixture(t)
	if _, err := Prefetch(context.Background(), m, cannedFake()); err != nil {
		t.Fatal(err)
	}
	other := cannedFake()
	other.name = "local-whisper:medium"
	if _, err := Build(context.Background(), m, other, nil); err != nil {
		t.Fatal(err)
	}
	if len(other.asked) != 2 {
		t.Errorf("a different backend was asked about %v, want both segments", other.asked)
	}
}

// The hash is the key, not the size: different audio of the same length must
// not be served the old words.
func TestSameSizeDifferentAudioMisses(t *testing.T) {
	m := cacheFixture(t)
	if _, err := Prefetch(context.Background(), m, cannedFake()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(m.Dir(), "mic-000.wav")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body[len(body)-1] ^= 0x7f
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	seal(t, m)

	late := cannedFake()
	if _, err := Build(context.Background(), m, late, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(late.asked, []string{"mic-000.wav"}) {
		t.Errorf("model asked about %v, want the altered mic-000.wav", late.asked)
	}
}

// The manifest's hash is a claim about the file. If the file grew after the
// claim was written — a resume killed before it closed the segment — the
// claim no longer describes it.
func TestFileChangedSinceManifestMisses(t *testing.T) {
	m := cacheFixture(t)
	if _, err := Prefetch(context.Background(), m, cannedFake()); err != nil {
		t.Fatal(err)
	}
	writeWAV(t, filepath.Join(m.Dir(), "mic-000.wav"), 48000, 2, 1) // not resealed

	late := cannedFake()
	if _, err := Build(context.Background(), m, late, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(late.asked, []string{"mic-000.wav"}) {
		t.Errorf("model asked about %v, want mic-000.wav, whose size no longer matches", late.asked)
	}
}
