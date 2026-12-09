// Package config holds the choices that must be made deliberately.
//
// There is exactly one of those so far, and it is which transcription backend
// runs. The default is local, and the file exists so that choosing otherwise —
// sending meeting audio to a third party — is something somebody wrote down
// rather than something that happened.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/alexj212/minutes/internal/deliver"
	"github.com/alexj212/minutes/internal/session"
	"github.com/alexj212/minutes/internal/transcribe"
)

// Transcription selects and configures a backend.
type Transcription struct {
	// Backend is "local-whisper" (the default) or "openai". Naming a hosted
	// backend is the act that lets audio leave this machine.
	Backend string `json:"backend,omitempty"`
	// Model is the backend's model name: a whisper size locally, an API model
	// name remotely.
	Model    string `json:"model,omitempty"`
	Language string `json:"language,omitempty"`
	// Device is where local inference runs: "cuda" or "cpu".
	Device string `json:"device,omitempty"`
	// BaseURL points a hosted backend somewhere OpenAI-compatible.
	BaseURL string `json:"baseUrl,omitempty"`
	// AfterStop transcribes automatically once a recording stops, in the
	// background. On by default: forgetting the second command is the common
	// case, and the supervisor is already detached so it costs nothing to wait
	// on.
	AfterStop bool `json:"afterStop"`
	// Live transcribes each segment as soon as it is finished, while the
	// meeting is still being recorded, so that stopping leaves only the last
	// few minutes to do. Off by default: it puts the model on the GPU during
	// the call. Local backends only — a hosted backend would upload the meeting
	// while it is still happening, before anybody has decided to keep it.
	Live bool `json:"live,omitempty"`
	// APIKeyEnv names the environment variable holding the key. The key itself
	// is deliberately not storable here: a config file gets copied, committed
	// and pasted into bug reports.
	APIKeyEnv string `json:"apiKeyEnv,omitempty"`
}

// Delivery decides where a meeting's notes go, and whether they go by
// themselves.
type Delivery struct {
	// To is the default destination when `--to` is not given. It defaults to
	// this node's own core session, which is the safe answer: delivering there
	// keeps the transcript on the machine that made it and puts a session with
	// a person behind it in the loop.
	To string `json:"to,omitempty"`
	// CoreSession names the destination that may receive a meeting
	// automatically. Anything else waits for somebody to ask, because sending
	// to another project is publishing rather than filing.
	CoreSession string `json:"coreSession,omitempty"`
	// Auto delivers to the core session once a transcript exists, provided the
	// transcript carries no stretches where the far end was silent.
	Auto bool `json:"auto"`
}

// Config is the whole of it.
// Silence stops a recording that nobody is in any more.
//
// Off unless StopAfterSeconds is set, deliberately. Stopping a recording that
// is still a meeting loses the rest of it until somebody notices a dialog, and
// a genuine two-minute pause — a break, a demo nobody narrates, somebody
// reading a document — is an ordinary thing for a meeting to contain. So this
// is something an operator turns on for their own meetings rather than
// something every recording inherits.
type Silence struct {
	// StopAfterSeconds is how long every track must be quiet before the
	// recording stops. Zero, the default, never stops.
	StopAfterSeconds int `json:"stopAfterSeconds,omitempty"`
	// ThresholdDBFS is the level at or below which audio counts as silence.
	// Zero uses capture.DefaultSilenceThresholdDBFS.
	//
	// Worth setting on a noisy desk: a room whose floor sits above the default
	// never goes quiet, and auto-stop then does nothing at all. `minutes list`
	// reports each segment's peak, which is where to read the floor from.
	ThresholdDBFS float64 `json:"thresholdDBFS,omitempty"`
}

// StopAfter is the configured window, or zero when auto-stop is off.
func (s Silence) StopAfter() time.Duration {
	if s.StopAfterSeconds <= 0 {
		return 0
	}
	return time.Duration(s.StopAfterSeconds) * time.Second
}

type Config struct {
	Transcription Transcription     `json:"transcription"`
	Delivery      Delivery          `json:"delivery"`
	Retention     session.Retention `json:"retention"`
	Silence       Silence           `json:"silence"`
}

// Path is where the config lives.
func Path() string {
	if p := os.Getenv("MINUTES_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "minutes.json"
	}
	return filepath.Join(home, ".config", "minutes", "config.json")
}

// defaultDevice is where local inference runs when nobody has said otherwise.
//
// "cuda" was hardcoded when the only machine that could record had an NVIDIA
// GPU. No Mac has CUDA, so on darwin that default cannot work at all — it is
// not a preference that happens to be wrong, it is a device that does not
// exist. The failure surfaces at the end of a meeting, after the audio is
// safely captured, which is a bad moment to discover a config default.
//
// Elsewhere "cuda" stays the default: the machine this was built for has a
// usable GPU, so the confidential path is also the fast one, and whisper's
// own error is caught and explains how to change it.
func defaultDevice() string {
	if runtime.GOOS == "darwin" {
		return "cpu"
	}
	return "cuda"
}

// Default is what runs when nobody has said otherwise: everything stays here,
// and a meeting goes to this machine's own session.
func Default() *Config {
	core := deliver.CoreSession()
	return &Config{
		Transcription: Transcription{
			Backend:   transcribe.BackendLocalWhisper,
			Model:     "small",
			Language:  "en",
			Device:    defaultDevice(),
			AfterStop: true,
		},
		Delivery: Delivery{
			To:          core,
			CoreSession: core,
			Auto:        true,
		},
		// Off. Deleting somebody's meetings without being asked is worse than
		// using their disk, so retention is opt-in — but when it is turned on,
		// an undelivered recording is protected unless that is turned off too.
		Retention: session.Retention{KeepUndelivered: true},
	}
}

// Load reads the config, falling back to defaults when there is none.
//
// A missing file is the ordinary case and not an error. A malformed one is an
// error: the alternative is silently ignoring what somebody wrote and running
// the default, and the default differs from what they asked for in exactly the
// way that matters.
func Load() (*Config, error) {
	body, err := os.ReadFile(Path())
	if err != nil {
		if os.IsNotExist(err) {
			return Default(), nil
		}
		return nil, err
	}
	cfg := Default()
	if err := json.Unmarshal(body, cfg); err != nil {
		return nil, fmt.Errorf("config at %s is unreadable: %w", Path(), err)
	}
	if cfg.Transcription.Backend == "" {
		cfg.Transcription.Backend = transcribe.BackendLocalWhisper
	}
	return cfg, nil
}

// TranscribeOptions turns the config into backend options, resolving the API
// key from the environment.
func (c *Config) TranscribeOptions(log func(string, ...any)) transcribe.Options {
	t := c.Transcription
	opt := transcribe.Options{
		Backend:  t.Backend,
		Model:    t.Model,
		Language: t.Language,
		Device:   t.Device,
		BaseURL:  t.BaseURL,
		Log:      log,
	}
	if t.APIKeyEnv != "" {
		opt.APIKey = os.Getenv(t.APIKeyEnv)
	}
	return opt
}
