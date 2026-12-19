package importer

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/alexj212/minutes/internal/manifest"
)

// Prior is what an earlier import of the same recording left behind.
type Prior int

const (
	// None: nothing here was imported from this audio or this device id.
	None Prior = iota
	// Done: this audio was imported and finished. Importing again is a no-op.
	Done
	// Interrupted: this audio was being imported and never finished — the
	// process died, or the import failed. It is safe to replace: an
	// unfinished import was never transcribed, so it was never delivered.
	Interrupted
	// Conflict: the device id is taken by DIFFERENT audio. Never overwritten.
	// A recorder whose settings were erased can restart its numbering, so a
	// reused id is not proof of a retry.
	Conflict
)

// Find looks through root for an earlier import, by the audio's hash first
// and the device's recording id second.
//
// The hash decides sameness, not the id and not the start time. The start time
// is what the directory is named for, and without a details file it comes from
// the file's modification time — which a second download changes. The id is
// the device's, and can be reused. The bytes are the recording.
//
// Called under the import lock, so a recording in the "recording" state here
// is not one being imported right now; it is one whose importer died.
func Find(root, device, sha string) (Prior, *manifest.Manifest, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return None, nil, nil
	}
	if err != nil {
		return None, nil, err
	}
	var conflict *manifest.Manifest
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := manifest.Load(filepath.Join(root, e.Name()))
		if err != nil || m.Imported == nil {
			continue
		}
		if strings.EqualFold(m.Imported.SHA256, sha) {
			if m.State == manifest.StateFailed || m.State == manifest.StateRecording {
				// Delivered is checked rather than assumed: replacing a
				// recording somebody has already sent notes from would
				// leave the notes pointing at audio that is gone.
				if m.Delivery == nil {
					return Interrupted, m, nil
				}
			}
			return Done, m, nil
		}
		if device != "" && m.Imported.Device == device && conflict == nil {
			conflict = m
		}
	}
	if conflict != nil {
		return Conflict, conflict, nil
	}
	return None, nil, nil
}
