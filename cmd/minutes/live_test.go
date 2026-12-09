package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alexj212/minutes/internal/config"
	"github.com/alexj212/minutes/internal/transcribe"
)

// Live transcription must never upload a meeting while it is happening. Pinned
// as a pair: the same config with a local backend has to start, or a worker
// that refused everything would pass.
func TestLiveRefusesBackendsThatUpload(t *testing.T) {
	t.Setenv("MINUTES_WHISPER", "/bin/true") // a local backend that resolves without whisper installed
	t.Setenv("MINUTES_TEST_KEY", "sk-test")

	cases := []struct {
		name, backend string
		live          bool
		want          string
		runs          bool
	}{
		{"local", transcribe.BackendLocalWhisper, true, "live transcription on", true},
		{"hosted", transcribe.BackendOpenAI, true, "uploads audio", false},
		{"off", transcribe.BackendLocalWhisper, false, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Transcription.Backend = c.backend
			cfg.Transcription.APIKeyEnv = "MINUTES_TEST_KEY"
			cfg.Transcription.Live = c.live

			var said []string
			l := startLive(t.TempDir(), cfg, func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) })
			select {
			case <-l.done:
				if c.runs {
					t.Errorf("worker did not start: %q", said)
				}
			default:
				if !c.runs {
					t.Errorf("worker started for %s: %q", c.name, said)
				}
			}
			got := strings.Join(said, "\n")
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("logged %q, want it to mention %q", got, c.want)
			}

			finished := make(chan struct{})
			go func() { l.Finish(ended()); close(finished) }()
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatal("Finish did not return")
			}
		})
	}
}
