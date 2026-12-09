package main

import (
	"context"
	"time"

	"github.com/alexj212/minutes/internal/config"
	"github.com/alexj212/minutes/internal/manifest"
	"github.com/alexj212/minutes/internal/transcribe"
	"github.com/alexj212/minutes/internal/transcript"
)

// livePoll is how often the live worker looks for newly finished segments.
// Segments are minutes long, so this only bounds how late after a rotation the
// work starts; reading the manifest is the whole cost of a poll that finds
// nothing.
const livePoll = 30 * time.Second

// liveTranscriber transcribes finished segments while the recording goes on.
//
// It never decides anything about the transcript. All it does is fill the
// per-segment cache that transcript.Build reads, so a recording transcribed
// with it is the same recording transcribed without it, and anything that goes
// wrong here costs time after stop rather than any of the meeting.
type liveTranscriber struct {
	stopNew chan struct{}
	cancel  context.CancelFunc
	done    chan struct{}
}

// startLive begins live transcription for the recording in dir, if the config
// asks for it. It always returns something Finish can be called on.
func startLive(dir string, cfg *config.Config, log func(string, ...any)) *liveTranscriber {
	l := &liveTranscriber{stopNew: make(chan struct{}), cancel: func() {}, done: make(chan struct{})}
	if !cfg.Transcription.Live {
		close(l.done)
		return l
	}
	opt := cfg.TranscribeOptions(func(string, ...any) {})
	opt.Background = true
	tr, err := transcribe.New(opt)
	if err != nil {
		log("live transcription is off for this recording: %v", err)
		close(l.done)
		return l
	}
	// Refused rather than warned about. Uploading after the meeting is a
	// choice made in the config; uploading during it would send a meeting
	// before anybody has decided whether it should have been recorded at all.
	if tr.SendsAudioOffMachine() {
		log("live transcription is off for this recording: %s uploads audio, and live "+
			"transcription only runs on a backend that keeps it here. It will be "+
			"transcribed after it stops, as before.", tr.Name())
		close(l.done)
		return l
	}
	log("live transcription on: finished segments are transcribed with %s as the meeting goes", tr.Name())

	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	go func() {
		defer close(l.done)
		tick := time.NewTicker(livePoll)
		defer tick.Stop()
		for {
			select {
			case <-l.stopNew:
				return
			case <-tick.C:
			}
			// A snapshot from disk, not the manifest capture is writing to:
			// Save is a rename, so this always reads a whole one.
			m, err := manifest.Load(dir)
			if err != nil {
				continue
			}
			if _, err := transcript.Prefetch(ctx, m, tr); err != nil {
				if ctx.Err() == nil {
					// Once, then stop. A broken model fails the same way every
					// thirty seconds, and transcription after stop will report
					// it properly with the recording intact.
					log("live transcription stopped: %v — the recording continues, "+
						"and will be transcribed after it stops", err)
				}
				return
			}
		}
	}()
	return l
}

// Finish stops live transcription. A batch already running is allowed to
// complete, because its segments would otherwise be transcribed again from
// scratch after stop — unless ctx ends first, which kills it.
func (l *liveTranscriber) Finish(ctx context.Context) {
	select {
	case <-l.stopNew:
	default:
		close(l.stopNew)
	}
	select {
	case <-l.done:
	case <-ctx.Done():
		l.cancel()
		<-l.done
	}
	l.cancel()
}
