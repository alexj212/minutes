package importer

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexj212/minutes/internal/manifest"
)

func prior(t *testing.T, root, name, device, sha string, st manifest.State) *manifest.Manifest {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := manifest.New(dir, name, "", 300)
	m.State = st
	m.Imported = &manifest.ImportRecord{SHA256: sha, Device: device}
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	return m
}

// The hash decides sameness, the id only detects a clash. Each case varies one
// of the two against a single earlier import.
func TestFindKeysOnTheAudioNotTheName(t *testing.T) {
	root := t.TempDir()
	prior(t, root, "a", "dev-1", "aaaa", manifest.StateStopped)
	// A captured recording is never mistaken for an import, whatever it holds.
	plain := manifest.New(filepath.Join(root, "b"), "b", "", 300)
	os.MkdirAll(plain.Dir(), 0o755)
	plain.Save()

	for _, c := range []struct {
		why, device, sha string
		want             Prior
	}{
		{"same id, same audio", "dev-1", "aaaa", Done},
		{"same audio, hash case differs", "dev-1", "AAAA", Done},
		{"same audio under another id", "dev-9", "aaaa", Done},
		{"same audio, no details file", "", "aaaa", Done},
		{"same id, different audio", "dev-1", "bbbb", Conflict},
		{"new id, new audio", "dev-2", "bbbb", None},
		{"no id, new audio", "", "bbbb", None},
	} {
		got, _, err := Find(root, c.device, c.sha)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: got %v, want %v", c.why, got, c.want)
		}
	}
}

// An import that never finished is replaceable — unless somebody delivered
// from it, which an unfinished import cannot have been, so that is guarded
// rather than assumed.
func TestUnfinishedImportIsReplaceableOnlyIfNeverDelivered(t *testing.T) {
	for _, st := range []manifest.State{manifest.StateFailed, manifest.StateRecording} {
		root := t.TempDir()
		m := prior(t, root, "a", "dev-1", "aaaa", st)
		if got, _, _ := Find(root, "dev-1", "aaaa"); got != Interrupted {
			t.Errorf("%s import: got %v, want Interrupted", st, got)
		}
		m.SetDelivery(manifest.DeliveryRecord{To: "x", At: time.Now()})
		if got, _, _ := Find(root, "dev-1", "aaaa"); got != Done {
			t.Errorf("%s import that was delivered: got %v, want Done (never replaced)", st, got)
		}
	}
}

func TestFindOnAMissingRootFindsNothing(t *testing.T) {
	got, _, err := Find(filepath.Join(t.TempDir(), "nope"), "x", "y")
	if err != nil || got != None {
		t.Errorf("got %v, %v", got, err)
	}
}
