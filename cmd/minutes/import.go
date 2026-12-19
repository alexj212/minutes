package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/alexj212/minutes/internal/importer"
	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/session"
	"github.com/alexj212/minutes/internal/transcript"
)

// cmdImport brings in a recording another device made.
//
// ffmpeg decodes whatever arrived — Ogg Opus from the wearable, a WAV, anything
// it reads — and the samples go through the segment writer capture uses. The
// device never has to know this program's on-disk format.
func cmdImport(args []string) int {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	root := fs.String("root", defaultRoot(), "where recordings are kept")
	metaPath := fs.String("meta", "", "the device's details file (title, start time, bookmarks)")
	name := fs.String("name", "", "a name for the recording; defaults to the details file's title")
	to := fs.String("to", "", "where the notes should go once a person has read the transcript")
	wearable := fs.Bool("wearable", true, "the device was body-worn; false for anything else")
	noTranscribe := fs.Bool("no-transcribe", false, "import only; transcribe later")
	seg := fs.Duration("segment", session.DefaultSegment, "segment length")
	files := parseFlags(fs, args)

	if len(files) != 1 {
		fmt.Fprintln(os.Stderr, "usage: minutes import AUDIO [--meta FILE] [--name NAME] [--to PROJECT]")
		return 2
	}
	src, err := filepath.Abs(files[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	info, err := os.Stat(src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		fmt.Fprintln(os.Stderr, "import needs ffmpeg to decode the audio, and it is not on PATH")
		return 1
	}

	sum, _, err := manifest.HashFile(src)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}

	rec := manifest.ImportRecord{Source: src, SHA256: sum, Wearable: *wearable, At: time.Now()}
	started := info.ModTime()
	rec.TimeSource = "file"
	var meta *importer.Meta
	var metaRaw []byte
	var bookmarks []float64
	if *metaPath != "" {
		meta, metaRaw, err = importer.ReadMeta(*metaPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 1
		}
		// The device says what it sent. A transfer that truncated or swapped
		// the file would otherwise be transcribed as though it were the meeting.
		if meta.Audio.SHA256 != "" && !strings.EqualFold(meta.Audio.SHA256, sum) {
			fmt.Fprintf(os.Stderr, "Refusing to import %s: it is not the file the details describe.\n", src)
			fmt.Fprintf(os.Stderr, "  details say sha256 %s\n  the file is     %s\n", meta.Audio.SHA256, sum)
			return 1
		}
		if meta.StartedAt != nil {
			started = *meta.StartedAt
			rec.TimeSource = meta.TimeSource
			if rec.TimeSource == "" {
				rec.TimeSource = "unknown"
			}
			rec.TimeSyncAgeSeconds = meta.TimeSyncAgeS
		}
		rec.Device = meta.ID
		bookmarks = meta.BookmarksS
		if *name == "" {
			*name = meta.Title
		}
	}

	// One import at a time on this root. Without it two resends arriving
	// together would both find nothing and both import, and an importer that
	// died could not be told apart from one still running. flock is released
	// by the kernel when the process dies, however it dies.
	unlock, busy, err := lockImports(*root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return exitTempFail
	}
	if busy {
		fmt.Fprintln(os.Stderr, "another import is running on this machine; try again shortly")
		return exitTempFail
	}
	defer unlock()

	device := ""
	if meta != nil {
		device = meta.ID
	}
	prior, pm, err := importer.Find(*root, device, sum)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return exitTempFail
	}
	switch prior {
	case importer.Done:
		fmt.Printf("already imported %s\n", pm.ID)
		if pm.Imported.Device != device {
			fmt.Printf("  the same audio, which came in under device id %q\n", pm.Imported.Device)
		}
		return finishImport(*root, pm, *noTranscribe)
	case importer.Conflict:
		fmt.Fprintf(os.Stderr, "Refusing to import: device id %q is already %s, which is different audio.\n", device, pm.ID)
		fmt.Fprintln(os.Stderr, "  Nothing was changed. A recorder whose settings were erased can reuse ids;")
		fmt.Fprintln(os.Stderr, "  a person has to decide which recording this is.")
		return exitConflict
	case importer.Interrupted:
		// Unfinished, never transcribed, never delivered: replaced whole,
		// rather than resumed, because the audio is the same bytes and a
		// fresh cut is simpler to trust than a half-written one.
		fmt.Printf("replacing an interrupted import of the same audio (%s)\n", pm.ID)
		if err := os.RemoveAll(pm.Dir()); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return exitTempFail
		}
	}

	id := session.NewID(started, *name)
	dir := filepath.Join(*root, id)
	// Different audio that started in the same second under the same name.
	// Rare, and not a reason to refuse: the hash already said it is new.
	for n := 2; ; n++ {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s-%d", session.NewID(started, *name), n)
		dir = filepath.Join(*root, id)
	}

	cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", src,
		"-ac", "1", "-ar", fmt.Sprint(importer.Rate), "-f", "s16le", "-")
	cmd.Stderr = os.Stderr
	pcm, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "starting ffmpeg: %v\n", err)
		return 1
	}
	m, ierr := importer.Import(importer.Options{
		Dir: dir, ID: id, Name: *name, SegmentSeconds: seg.Seconds(),
		StartedAt: started, Record: rec, Bookmarks: bookmarks, MetaRaw: metaRaw,
	}, pcm)
	werr := cmd.Wait()
	if werr != nil {
		// The decoder failing part-way leaves a recording that ends early and
		// looks complete. Mark it failed rather than let it pass as the whole.
		// It is the input, so trying again will not help: exit 1.
		ierr = fmt.Errorf("ffmpeg could not decode %s: %v", src, werr)
		if m != nil {
			m.Finish(ierr)
		}
	}
	if ierr != nil {
		fmt.Fprintf(os.Stderr, "import failed: %v\n", ierr)
		if m != nil {
			fmt.Fprintf(os.Stderr, "  what was written is in %s; importing again replaces it\n", dir)
		}
		if werr != nil {
			return 1
		}
		// Writing failed — the disk, most likely. Worth another try.
		return exitTempFail
	}
	if *to != "" {
		if err := m.SetIntendedFor(*to); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
		}
	}

	fmt.Printf("imported %s\n", id)
	fmt.Printf("  %s of audio, %d segment(s), started %s (clock: %s)\n",
		fmt.Sprintf("%.1f min", m.Duration()/60), len(m.Tracks[0].Segments),
		m.StartedAt.Format("2006-01-02 15:04 MST"), rec.TimeSource)
	if len(bookmarks) > 0 {
		fmt.Printf("  %d bookmark(s)\n", len(bookmarks))
	}
	fmt.Printf("  files: %s\n", dir)
	return finishImport(*root, m, *noTranscribe)
}

// Exit codes a caller that resends can act on. 0 covers "already imported":
// for a resend, finding the work done IS success.
const (
	// exitConflict: will not work by trying again; a person has to decide.
	exitConflict = 3
	// exitTempFail is sysexits' EX_TEMPFAIL: nothing is wrong with the
	// input, try again later.
	exitTempFail = 75
)

// finishImport transcribes an imported recording if that has not happened yet.
// Shared by a fresh import and a repeated one, so a resend after a failed
// transcription finishes the job instead of stopping at "already imported".
func finishImport(root string, m *manifest.Manifest, noTranscribe bool) int {
	if noTranscribe {
		if m.Transcript == nil {
			fmt.Printf("\nnext: minutes transcribe %s\n", m.ID)
		}
		return 0
	}
	if m.Transcript == nil {
		fmt.Println()
		if rc := cmdTranscribe([]string{"--root", root, m.ID}); rc != 0 {
			// The recording is safe on disk; only the transcript is missing,
			// and importing again will finish it.
			return exitTempFail
		}
	}
	fmt.Printf("\nRead the transcript before it goes anywhere; an import is never delivered by itself.\n")
	fmt.Printf("  %s\n", filepath.Join(m.Dir(), transcript.TextName))
	fmt.Printf("then: minutes deliver %s --reviewed\n", m.ID)
	return 0
}

// lockImports takes the import lock for a root, without waiting.
func lockImports(root string) (unlock func(), busy bool, err error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(root, ".import.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() { f.Close() }, false, nil
}
