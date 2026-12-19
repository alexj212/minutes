package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

	id := session.NewID(started, *name)
	dir := filepath.Join(*root, id)
	if _, err := os.Stat(dir); err == nil {
		fmt.Fprintf(os.Stderr, "%s already exists; was this imported before?\n", dir)
		return 1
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
	if werr := cmd.Wait(); werr != nil && ierr == nil {
		// The decoder failing part-way leaves a recording that ends early and
		// looks complete. Mark it failed rather than let it pass as the whole.
		ierr = fmt.Errorf("ffmpeg: %v", werr)
		if m != nil {
			m.Finish(ierr)
		}
	}
	if ierr != nil {
		fmt.Fprintf(os.Stderr, "import failed: %v\n", ierr)
		if m != nil {
			fmt.Fprintf(os.Stderr, "  what was written is in %s\n", dir)
		}
		return 1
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
	if *noTranscribe {
		fmt.Printf("\nnext: minutes transcribe %s\n", id)
		return 0
	}
	fmt.Println()
	if rc := cmdTranscribe([]string{"--root", *root, id}); rc != 0 {
		return rc
	}
	fmt.Printf("\nRead the transcript before it goes anywhere; an import is never delivered by itself.\n")
	fmt.Printf("  %s\n", filepath.Join(dir, transcript.TextName))
	fmt.Printf("then: minutes deliver %s --reviewed\n", id)
	return 0
}
