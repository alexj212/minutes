package importer

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/transcribe"
	"github.com/alexj212/minutes/internal/transcript"
)

// pcm is secs of a tone at Rate, as ffmpeg would hand it over.
func pcm(secs float64) *bytes.Reader {
	n := int(secs * Rate)
	var b bytes.Buffer
	for i := 0; i < n; i++ {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/Rate))
		binary.Write(&b, binary.LittleEndian, v)
	}
	return bytes.NewReader(b.Bytes())
}

var start = time.Date(2026, 12, 18, 14, 30, 2, 0, time.FixedZone("EST", -5*3600))

const metaWithLocation = `{"id":"dev-1","title":"Design review","started_at":"2026-12-18T14:30:02-05:00",
 "time_source":"iphone","time_sync_age_s":40,"bookmarks_s":[1.2],
 "location":{"status":"fixed","lat":12.3456,"lon":-65.4321,"accuracy_m":12,"age_s":3}}`

func importTone(t *testing.T, secs float64) *manifest.Manifest {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "rec")
	age := 40.0
	m, err := Import(Options{
		Dir: dir, ID: "rec", Name: "Design review", SegmentSeconds: 1,
		StartedAt: start, Bookmarks: []float64{1.2},
		Record:  manifest.ImportRecord{Source: "/x.ogg", SHA256: "abc", Wearable: true, TimeSource: "iphone", TimeSyncAgeSeconds: &age},
		MetaRaw: []byte(metaWithLocation),
	}, pcm(secs))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// An import has to come out exactly as a capture would: segments cut on the
// segment length, each closed, hashed and measured, because the transcription
// cache and the silence skip both key on those fields.
func TestImportIsSegmentedLikeACapture(t *testing.T) {
	m := importTone(t, 2.5)

	if m.State != manifest.StateStopped {
		t.Fatalf("state = %s, want stopped (%s)", m.State, m.Error)
	}
	if len(m.Tracks) != 1 || m.Tracks[0].Name != Track {
		t.Fatalf("tracks = %+v, want one %q track", m.Tracks, Track)
	}
	segs := m.Tracks[0].Segments
	if len(segs) != 3 {
		t.Fatalf("got %d segments for 2.5s at 1s each, want 3", len(segs))
	}
	wantFrames := []uint64{Rate, Rate, Rate / 2}
	for i, s := range segs {
		if s.Frames != wantFrames[i] {
			t.Errorf("segment %d: %d frames, want %d", i, s.Frames, wantFrames[i])
		}
		if !s.Complete || s.SHA256 == "" {
			t.Errorf("segment %d is not sealed (complete=%v sha=%q)", i, s.Complete, s.SHA256)
		}
		if s.PeakDBFS < -20 {
			t.Errorf("segment %d peak %.1f dBFS; the tone is about -12", i, s.PeakDBFS)
		}
	}
	if !m.StartedAt.Equal(start) {
		t.Errorf("startedAt = %v, want the device's %v", m.StartedAt, start)
	}
	if m.StoppedAt == nil || m.StoppedAt.Sub(start) != 2500*time.Millisecond {
		t.Errorf("stoppedAt = %v, want start + the audio's own 2.5s", m.StoppedAt)
	}
	if m.Imported == nil || !m.Imported.Wearable || m.Imported.MetaFile != MetaFile {
		t.Errorf("imported record = %+v", m.Imported)
	}
}

// The device's location is kept beside the audio and nowhere that travels.
// The pair: the kept file has it, the manifest and transcript do not — so a
// manifest that dropped location because nothing was ever written would not
// pass by accident.
func TestLocationStaysInTheDeviceFile(t *testing.T) {
	m := importTone(t, 1.5)

	kept, err := os.ReadFile(filepath.Join(m.Dir(), MetaFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(kept), "12.3456") {
		t.Fatal("the device's details file was not kept as it arrived")
	}
	if fi, _ := os.Stat(filepath.Join(m.Dir(), MetaFile)); fi.Mode().Perm() != 0o600 {
		t.Errorf("details file mode %v, want 0600: it can carry a location", fi.Mode().Perm())
	}

	man, _ := os.ReadFile(filepath.Join(m.Dir(), manifest.Name))
	tr, err := transcript.Build(context.Background(), m, oneLine{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for what, body := range map[string]string{"manifest": string(man), "transcript": tr.Text()} {
		if strings.Contains(body, "12.3456") || strings.Contains(body, "65.4321") {
			t.Errorf("the %s carries the device's location", what)
		}
	}
}

type oneLine struct{}

func (oneLine) Name() string               { return "fake" }
func (oneLine) SendsAudioOffMachine() bool { return false }
func (oneLine) Transcribe(_ context.Context, paths []string) ([][]transcribe.Utterance, error) {
	out := make([][]transcribe.Utterance, len(paths))
	for i := range paths {
		out[i] = []transcribe.Utterance{{Start: 0.1, End: 0.9, Text: "said something", NoSpeechProb: 0.001}}
	}
	return out, nil
}

// What a wearable import looks like to whoever reads it: nobody is credited,
// the microphone is not reported missing, it says a body-worn device made it,
// and the bookmark sits where it was made.
func TestImportedTranscriptSaysWhatItIs(t *testing.T) {
	m := importTone(t, 2.5)
	tr, err := transcript.Build(context.Background(), m, oneLine{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Unattributed {
		t.Error("a one-microphone import was given speaker labels")
	}
	if tr.MicrophoneLost {
		t.Error("the import's own audio was reported missing")
	}
	text := tr.Text()
	if !strings.Contains(text, "body-worn device") {
		t.Errorf("the transcript does not say a wearable made it:\n%s", text)
	}
	if strings.Contains(text, "This meeting was recorded.") {
		t.Error("the transcript calls a wearable recording a meeting")
	}
	// Lines at 0.1, 1.1 and 2.1; the bookmark at 1.2 belongs before 2.1.
	bm := strings.Index(text, "[bookmark 00:00:01]")
	second := strings.Index(text, "[00:00:01]")
	third := strings.Index(text, "[00:00:02]")
	if bm < 0 || !(second < bm && bm < third) {
		t.Errorf("bookmark not placed between the lines either side of it:\n%s", text)
	}
}

// Audio that decodes to nothing is a failed import, not an empty recording.
func TestEmptyAudioFailsTheImport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rec")
	m, err := Import(Options{Dir: dir, ID: "rec", SegmentSeconds: 1, StartedAt: start,
		Record: manifest.ImportRecord{TimeSource: "file"}}, bytes.NewReader(nil))
	if err == nil {
		t.Fatal("an import of no audio succeeded")
	}
	if m == nil || m.State != manifest.StateFailed {
		t.Fatalf("manifest = %+v, want a failed recording that says so", m)
	}
}
