// Package importer brings in a recording another device made.
//
// The audio goes through the same segment writer capture uses, so an import is
// indistinguishable on disk from a recording made here: five-minute segments
// addressed by frame offset, each hashed and measured when it closes. That is
// the point of importing rather than having the device write a recording
// directory itself — the manifest's invariants stay this program's to keep.
//
// What differs is said in the manifest's Imported record, and it matters
// downstream: an import has one microphone and no far end, so it cannot say
// who spoke, and the guard that catches private room audio in a meeting does
// not fire for it. So an import is never delivered by anything but a person.
package importer

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/segment"
)

// Rate is what imported audio is decoded to. Whisper works at 16 kHz whatever
// it is given, so decoding higher would only make the segments bigger.
const Rate = 16000

// Track is the name the imported audio is stored under. It is the microphone:
// one device, one source, and naming it anything else would make the
// transcript report the microphone as missing.
const Track = "mic"

// MetaFile is the name the device's details file is kept under, beside the
// audio. Written 0600: it can carry a location.
const MetaFile = "source.json"

// Meta is the details file a device sends with its audio.
//
// Only the fields read are declared. Location is not among them, on purpose:
// the file is copied whole and kept, but this program does not read where
// somebody was, so nothing it writes can carry it.
type Meta struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	StartedAt    *time.Time `json:"started_at"`
	TimeSource   string     `json:"time_source"`
	TimeSyncAgeS *float64   `json:"time_sync_age_s"`
	DurationS    float64    `json:"duration_s"`
	BookmarksS   []float64  `json:"bookmarks_s"`
	Audio        struct {
		Codec  string `json:"codec"`
		RateHz int    `json:"rate_hz"`
		SHA256 string `json:"sha256"`
	} `json:"audio"`
}

// ReadMeta parses a device's details file.
func ReadMeta(path string) (*Meta, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return &m, raw, nil
}

// Options describe one import.
type Options struct {
	Dir, ID, Name  string
	SegmentSeconds float64
	StartedAt      time.Time
	Record         manifest.ImportRecord
	Bookmarks      []float64
	// MetaRaw is the device's details file, kept as it arrived.
	MetaRaw []byte
}

// Import writes PCM — 16-bit little-endian, mono, at Rate — into a new
// recording directory and returns its manifest.
//
// The manifest is saved before the first sample, as capture does, so an import
// that dies half-way leaves a recording that says it failed rather than a
// directory of segments nothing describes.
func Import(opt Options, pcm io.Reader) (*manifest.Manifest, error) {
	if err := os.MkdirAll(opt.Dir, 0o755); err != nil {
		return nil, err
	}
	m := manifest.New(opt.Dir, opt.ID, opt.Name, opt.SegmentSeconds)
	m.StartedAt = opt.StartedAt
	m.Platform = "imported"
	rec := opt.Record
	if opt.MetaRaw != nil {
		if err := os.WriteFile(filepath.Join(opt.Dir, MetaFile), opt.MetaRaw, 0o600); err != nil {
			return nil, err
		}
		rec.MetaFile = MetaFile
	}
	m.Imported = &rec
	m.Bookmarks = opt.Bookmarks
	if err := m.Save(); err != nil {
		return nil, err
	}

	err := write(m, pcm)
	if err == nil && m.Duration() == 0 {
		err = errors.New("the audio decoded to nothing")
	}
	if err := m.Finish(err); err != nil {
		return m, err
	}
	// Finish stamps the time the import ended. What a reader wants is when the
	// recording did, which the audio's own length says.
	end := m.StartedAt.Add(time.Duration(m.Duration() * float64(time.Second)))
	m.StoppedAt = &end
	if serr := m.Save(); serr != nil && err == nil {
		err = serr
	}
	return m, err
}

func write(m *manifest.Manifest, pcm io.Reader) error {
	if err := m.SetTrack(Track, "imported", Rate, 1); err != nil {
		return err
	}
	w, err := segment.NewWriter(m.Dir(), Track, Rate, 1, m.SegmentSeconds)
	if err != nil {
		return err
	}
	w.OnSegment = func(seg manifest.Segment) error { return m.PutSegment(Track, seg) }

	r := bufio.NewReaderSize(pcm, 1<<16)
	buf := make([]byte, 1<<15) // ~1 s at 16 kHz
	samples := make([]int16, len(buf)/2)
	var offset uint64
	for {
		n, rerr := io.ReadFull(r, buf)
		// A trailing odd byte is half a sample: there is nothing to place.
		frames := n / 2
		for i := 0; i < frames; i++ {
			samples[i] = int16(binary.LittleEndian.Uint16(buf[2*i:]))
		}
		if frames > 0 {
			if err := w.WriteAt(offset, samples[:frames], 0); err != nil {
				w.Close()
				return err
			}
			offset += uint64(frames)
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			w.Close()
			return rerr
		}
	}
	return w.Close()
}
