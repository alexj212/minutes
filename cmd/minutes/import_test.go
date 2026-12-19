package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexj212/minutes/internal/config"
	"github.com/alexj212/minutes/internal/manifest"
)

func importedRecording(t *testing.T, imported bool) (root string, m *manifest.Manifest) {
	t.Helper()
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "rec"), 0o755); err != nil {
		t.Fatal(err)
	}
	m = manifest.New(filepath.Join(root, "rec"), "rec", "", 300)
	m.State = manifest.StateStopped
	if imported {
		m.Imported = &manifest.ImportRecord{Source: "/x.ogg", Wearable: true, TimeSource: "iphone"}
	}
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	return root, m
}

// An import is refused until a person says they have read it. The pair is the
// flag: without it the refusal (2), with it the command carries on to the next
// check — here the temporary directory (1) — so a gate that refused everything,
// or nothing, would not pass.
func TestDeliverRefusesAnImportUntilReviewed(t *testing.T) {
	root, _ := importedRecording(t, true)
	if rc := cmdDeliver([]string{"--root", root, "--to", "x", "rec"}); rc != 2 {
		t.Errorf("unreviewed import: exit %d, want 2 (refused for review)", rc)
	}
	if rc := cmdDeliver([]string{"--root", root, "--to", "x", "--reviewed", "rec"}); rc == 2 {
		t.Error("--reviewed did not get past the review gate")
	}

	// And a recording made here is not asked for a review it does not need.
	root, _ = importedRecording(t, false)
	if rc := cmdDeliver([]string{"--root", root, "--to", "x", "rec"}); rc == 2 {
		t.Error("a captured recording was refused as though it were imported")
	}
}

// Automatic delivery never sends an import, and says why where `list` can see
// it. The pair: the same recording not imported is not held for that reason.
func TestAutoDeliverHoldsImports(t *testing.T) {
	cfg := &config.Config{}
	cfg.Delivery.Auto = true
	cfg.Delivery.To = "core"
	log := func(string, ...any) {}

	_, m := importedRecording(t, true)
	autoDeliver(context.Background(), m, cfg, log)
	if m.DeliveryHeld == "" || m.Delivery != nil {
		t.Errorf("import: held=%q delivery=%+v, want held and not delivered", m.DeliveryHeld, m.Delivery)
	}

	_, m = importedRecording(t, false)
	autoDeliver(context.Background(), m, cfg, log)
	if m.DeliveryHeld != "" {
		t.Errorf("captured recording held as an import: %q", m.DeliveryHeld)
	}
}

// tone writes a short Ogg Opus file with ffmpeg; freq makes different audio.
func tone(t *testing.T, dir string, freq int) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	path := filepath.Join(dir, fmt.Sprintf("tone-%d.ogg", freq))
	out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi",
		"-i", fmt.Sprintf("sine=frequency=%d:duration=2:sample_rate=16000", freq),
		"-c:a", "libopus", "-b:a", "16k", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	return path
}

func metaFor(t *testing.T, dir, id, audio string) string {
	t.Helper()
	sum, _, err := manifest.HashFile(audio)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+"-"+filepath.Base(audio)+".json")
	body := fmt.Sprintf(`{"id":%q,"title":"walk","started_at":"2026-12-18T14:30:02-05:00",
		"time_source":"iphone","audio":{"sha256":%q}}`, id, sum)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func recordings(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// A resend of the same recording succeeds without importing it again. Exit 0
// both times, one recording on disk — and the second call must not be what
// created it, so the first is checked before the second runs.
func TestImportingTheSameRecordingTwiceIsANoOp(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	audio := tone(t, src, 440)
	meta := metaFor(t, src, "rec-1", audio)

	if rc := cmdImport([]string{"--root", root, "--no-transcribe", "--meta", meta, audio}); rc != 0 {
		t.Fatalf("first import: exit %d", rc)
	}
	first := recordings(t, root)
	if len(first) != 1 {
		t.Fatalf("first import made %v", first)
	}
	if rc := cmdImport([]string{"--root", root, "--no-transcribe", "--meta", meta, audio}); rc != 0 {
		t.Fatalf("resend: exit %d, want 0", rc)
	}
	if got := recordings(t, root); len(got) != 1 {
		t.Errorf("resend made a second recording: %v", got)
	}

	// Without the details file the start time is the file's mtime, which a
	// second download changes. The audio is still the audio.
	future := time.Now().Add(time.Hour)
	os.Chtimes(audio, future, future)
	if rc := cmdImport([]string{"--root", root, "--no-transcribe", audio}); rc != 0 {
		t.Fatalf("re-download without details: exit %d, want 0", rc)
	}
	if got := recordings(t, root); len(got) != 1 {
		t.Errorf("a re-downloaded file was imported again: %v", got)
	}
}

// A reused device id on different audio is refused and touches nothing. The
// pair: a new id on that same audio imports fine, so the refusal is about the
// clash and not about the audio.
func TestReusedIdOnDifferentAudioIsRefused(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	a, b := tone(t, src, 440), tone(t, src, 880)
	if rc := cmdImport([]string{"--root", root, "--no-transcribe", "--meta", metaFor(t, src, "rec-1", a), a}); rc != 0 {
		t.Fatalf("first import: exit %d", rc)
	}
	before, _ := os.ReadFile(filepath.Join(root, recordings(t, root)[0], manifest.Name))

	if rc := cmdImport([]string{"--root", root, "--no-transcribe", "--meta", metaFor(t, src, "rec-1", b), b}); rc != exitConflict {
		t.Errorf("same id, different audio: exit %d, want %d", rc, exitConflict)
	}
	after, _ := os.ReadFile(filepath.Join(root, recordings(t, root)[0], manifest.Name))
	if len(recordings(t, root)) != 1 || string(before) != string(after) {
		t.Error("a refused import changed what was already there")
	}

	if rc := cmdImport([]string{"--root", root, "--no-transcribe", "--meta", metaFor(t, src, "rec-2", b), b}); rc != 0 {
		t.Errorf("new id, that audio: exit %d, want 0", rc)
	}
}

// An import whose process died is replaced by the retry, not reported as done.
func TestRetryReplacesAnInterruptedImport(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	audio := tone(t, src, 440)
	meta := metaFor(t, src, "rec-1", audio)
	cmdImport([]string{"--root", root, "--no-transcribe", "--meta", meta, audio})
	dir := filepath.Join(root, recordings(t, root)[0])
	m, _ := manifest.Load(dir)
	m.SetState(manifest.StateRecording) // what a killed importer leaves
	os.Remove(filepath.Join(dir, "mic-000.wav"))

	if rc := cmdImport([]string{"--root", root, "--no-transcribe", "--meta", meta, audio}); rc != 0 {
		t.Fatalf("retry: exit %d", rc)
	}
	m, err := manifest.Load(filepath.Join(root, recordings(t, root)[0]))
	if err != nil || m.State != manifest.StateStopped {
		t.Fatalf("after retry: %v, state %v", err, m.State)
	}
	if _, err := os.Stat(filepath.Join(m.Dir(), "mic-000.wav")); err != nil {
		t.Error("the retry did not re-import the missing audio")
	}
}

// Another import holding the lock means "later", never "failed".
func TestImportWhileAnotherRunsSaysTryLater(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	audio := tone(t, src, 440)
	unlock, busy, err := lockImports(root)
	if err != nil || busy {
		t.Fatalf("lock: %v busy=%v", err, busy)
	}
	rc := cmdImport([]string{"--root", root, "--no-transcribe", audio})
	unlock()
	if rc != exitTempFail {
		t.Errorf("while locked: exit %d, want %d", rc, exitTempFail)
	}
	if rc := cmdImport([]string{"--root", root, "--no-transcribe", audio}); rc != 0 {
		t.Errorf("after unlock: exit %d, want 0", rc)
	}
}

// A transcriber that was killed leaves the recording saying "transcribing".
// Running transcribe again must not restore that state when it ends, or the
// recording claims to be mid-transcription forever. The pair: a recording that
// was stopped goes back to stopped either way, so only the stale case moves.
func TestRerunAfterAKilledTranscriptionDoesNotStayTranscribing(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(cfgPath, []byte(`{"transcription":{"backend":"local-whisper"}}`), 0o644)
	t.Setenv("MINUTES_CONFIG", cfgPath)
	t.Setenv("MINUTES_WHISPER", "/bin/false") // fails at once, after the state is set

	for _, was := range []manifest.State{manifest.StateTranscribing, manifest.StateStopped} {
		root, m := importedRecording(t, true)
		m.SetState(was)
		cmdTranscribe([]string{"--root", root, "rec"})
		after, err := manifest.Load(m.Dir())
		if err != nil {
			t.Fatal(err)
		}
		if after.State != manifest.StateStopped {
			t.Errorf("was %s: state after rerun = %s, want stopped", was, after.State)
		}
	}
}

// A resend finishes a transcription that failed, rather than stopping at
// "already imported". With whisper failing, a resend that tried reports
// try-later (75); the same resend with --no-transcribe reports success — so
// the 75 is the transcription being attempted, not the import failing.
func TestResendRetriesAMissingTranscript(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(cfgPath, []byte(`{"transcription":{"backend":"local-whisper"}}`), 0o644)
	t.Setenv("MINUTES_CONFIG", cfgPath)
	t.Setenv("MINUTES_WHISPER", "/bin/false")

	src, root := t.TempDir(), t.TempDir()
	audio := tone(t, src, 440)
	if rc := cmdImport([]string{"--root", root, "--no-transcribe", audio}); rc != 0 {
		t.Fatalf("import: exit %d", rc)
	}
	if rc := cmdImport([]string{"--root", root, audio}); rc != exitTempFail {
		t.Errorf("resend with transcription failing: exit %d, want %d", rc, exitTempFail)
	}
	if rc := cmdImport([]string{"--root", root, "--no-transcribe", audio}); rc != 0 {
		t.Errorf("resend with --no-transcribe: exit %d, want 0", rc)
	}
}
