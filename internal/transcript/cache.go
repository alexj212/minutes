package transcript

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/transcribe"
	"github.com/alexj212/minutes/internal/wav"
)

// CacheDir holds what the speech model said about each finished segment, inside
// the recording's own directory.
//
// It exists so that the slow part of transcription can happen while the meeting
// is still going. Each segment is transcribed independently — whisper is run
// with --condition_on_previous_text False — so a segment's utterances do not
// depend on when it was transcribed or what it was batched with, and a
// transcript assembled from cached segments is the one a single batch after
// stop would have produced. Everything that needs the whole recording (merging,
// echo suppression, the model-doubt filter, attribution) runs after, and takes
// seconds.
//
// It holds transcript text, so it is exactly as sensitive as the transcript
// beside it and leaves with the directory when the recording is removed.
const CacheDir = "transcribe-cache"

// cacheEntry is one segment's raw model output.
//
// Keyed on the segment's SHA-256, which the segment writer records only once a
// segment is closed. That is what makes a resume safe: auto-stop can stop a
// recording and the operator can carry on, and the resumed audio usually lands
// back in the segment it left — that file is reopened and appended to, its hash
// changes, and the stale entry stops matching. A cache keyed on the file name
// would serve the first half of that segment and silently drop the second.
type cacheEntry struct {
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Backend string `json:"backend"`
	// TrimSeconds is the leading silence removed before the model heard it,
	// which every utterance time is relative to.
	TrimSeconds float64                `json:"trimSeconds"`
	Utterances  []transcribe.Utterance `json:"utterances"`
}

func cachePath(dir, file string) string {
	return filepath.Join(dir, CacheDir, strings.TrimSuffix(file, filepath.Ext(file))+".json")
}

// readCache returns the entry for a segment if it was made from these exact
// bytes by this exact backend. A segment with no hash is still being written —
// or was cut off by a crash — and is never served from the cache.
func readCache(dir string, seg manifest.Segment, backend string) (cacheEntry, bool) {
	if seg.SHA256 == "" {
		return cacheEntry{}, false
	}
	body, err := os.ReadFile(cachePath(dir, seg.File))
	if err != nil {
		return cacheEntry{}, false
	}
	var e cacheEntry
	if json.Unmarshal(body, &e) != nil {
		return cacheEntry{}, false
	}
	if e.SHA256 != seg.SHA256 || e.Backend != backend {
		return cacheEntry{}, false
	}
	// The manifest's hash is a claim about the file; the size on disk is a
	// cheap check that the claim still describes it.
	if fi, err := os.Stat(filepath.Join(dir, seg.File)); err != nil || fi.Size() != e.Size {
		return cacheEntry{}, false
	}
	return e, true
}

func writeCache(dir string, seg manifest.Segment, e cacheEntry) error {
	if seg.SHA256 == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(dir, CacheDir), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	path := cachePath(dir, seg.File)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// resolve returns each job's utterances, asking the model only about segments
// the cache cannot answer for. Each returned job's start includes the leading
// silence trimmed from it. transcribed is how many files the model was given.
func resolve(ctx context.Context, dir string, t transcribe.Transcriber, jobs []job) (out []job, results [][]transcribe.Utterance, transcribed int, err error) {
	backend := t.Name()
	out = make([]job, len(jobs))
	results = make([][]transcribe.Utterance, len(jobs))

	trimDir, err := os.MkdirTemp("", "minutes-trim-")
	if err != nil {
		return nil, nil, 0, err
	}
	defer os.RemoveAll(trimDir)

	var paths []string
	var pending []int
	trims := make([]float64, len(jobs))
	for i, j := range jobs {
		out[i] = j
		if e, ok := readCache(dir, j.seg, backend); ok {
			out[i].start += e.TrimSeconds
			results[i] = e.Utterances
			continue
		}
		// Trim each segment's leading silence and carry the offset forward. A
		// speech model given a file that opens with silence anchors its first
		// utterance at zero instead of where the speech is, and the system track
		// opens that way in every recording because the render endpoint is idle
		// until something plays.
		trimmed := filepath.Join(trimDir, filepath.Base(j.path))
		skipped, err := wav.TrimLeadingSilence(j.path, trimmed)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("preparing %s: %w", filepath.Base(j.path), err)
		}
		trims[i] = skipped
		out[i].start += skipped
		paths = append(paths, trimmed)
		pending = append(pending, i)
	}
	if len(paths) == 0 {
		return out, results, 0, nil
	}

	// One call for every uncached segment of both tracks, so the model is
	// loaded once.
	got, err := t.Transcribe(ctx, paths)
	if err != nil {
		return nil, nil, 0, err
	}
	if len(got) != len(paths) {
		return nil, nil, 0, fmt.Errorf("transcriber returned %d results for %d files", len(got), len(paths))
	}
	for k, i := range pending {
		results[i] = got[k]
		fi, serr := os.Stat(jobs[i].path)
		if serr != nil {
			continue
		}
		// A failed cache write costs the next run some time, never the
		// transcript, so it is not an error here.
		_ = writeCache(dir, jobs[i].seg, cacheEntry{
			SHA256: jobs[i].seg.SHA256, Size: fi.Size(), Backend: backend,
			TrimSeconds: trims[i], Utterances: got[k],
		})
	}
	return out, results, len(paths), nil
}

// Prefetch transcribes every finished segment that is not yet cached, so that
// transcribing the whole recording later only has the tail left to do.
//
// It is given a manifest that may still be growing, and touches only segments
// the writer has closed: a segment still being written has no hash, and its
// text is not final. It returns how many segments it transcribed.
func Prefetch(ctx context.Context, m *manifest.Manifest, t transcribe.Transcriber) (int, error) {
	jobs, _ := collect(m, nil)
	ready := jobs[:0]
	for _, j := range jobs {
		if j.seg.Complete && j.seg.SHA256 != "" {
			ready = append(ready, j)
		}
	}
	if len(ready) == 0 {
		return 0, nil
	}
	_, _, n, err := resolve(ctx, m.Dir(), t, ready)
	return n, err
}

// Remaining is how many seconds of audio, across every track, a transcription
// with this backend would still have to give the model — what is left once the
// cache has answered for what it can. It is what a wait should be estimated
// from: with live transcription on, quoting the whole meeting would promise
// a quarter of an hour for a job of a minute.
func Remaining(m *manifest.Manifest, backend string) float64 {
	jobs, _ := collect(m, nil)
	var s float64
	for _, j := range jobs {
		if _, ok := readCache(m.Dir(), j.seg, backend); !ok {
			s += j.seg.DurationSeconds
		}
	}
	return s
}
