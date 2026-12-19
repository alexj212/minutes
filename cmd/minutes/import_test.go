package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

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
