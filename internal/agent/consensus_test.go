package agent

import (
	"context"
	"testing"

	"kodadev.in/koda/internal/auth"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func TestDebateConsensusEngine(t *testing.T) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}
	defer func() { _ = st.Close() }()

	fm, err := auth.NewFederationManager(st, tmpDir)
	if err != nil {
		t.Fatalf("NewFederationManager failed: %v", err)
	}
	_ = fm.SeedDefaultAccounts(config.Config{})

	reg := provider.NewRegistry(config.Config{}, nil)
	omni := provider.NewOmniRouter(reg, fm)
	engine := NewConsensusEngine(omni, st)

	targets := []provider.RouteTarget{
		{
			AccountID:   "acc_test1",
			AccountName: "Sandbox Primary",
			ProviderID:  "koda-sandbox",
			ModelID:     "koda-diagnostic-v1",
			ModelName:   "Koda Diagnostic v1",
		},
		{
			AccountID:   "acc_test2",
			AccountName: "Sandbox Critic",
			ProviderID:  "koda-sandbox",
			ModelID:     "koda-critic-v1",
			ModelName:   "Koda Adversarial Critic v1",
		},
	}

	project := domain.Project{
		ID:   "proj_test",
		Name: "Test Project",
	}

	var eventsReceived []string
	report, err := engine.ExecuteDebateStream(
		context.Background(),
		"Design an immutable append-only audit log for high-frequency financial events",
		project,
		targets,
		func(ev domain.DebateStreamEvent) error {
			eventsReceived = append(eventsReceived, ev.Type)
			return nil
		},
	)

	if err != nil {
		t.Fatalf("ExecuteDebateStream failed: %v", err)
	}

	if report == nil {
		t.Fatal("Expected non-nil DebateConsensusReport")
	}

	if len(report.Contributions) != 2 {
		t.Fatalf("Expected 2 contributions, got %d", len(report.Contributions))
	}

	if len(report.Critiques) != 2 { // 2 models reviewing each other
		t.Fatalf("Expected 2 peer critiques, got %d", len(report.Critiques))
	}

	if report.ConsensusScore < 1.0 || report.ConsensusScore > 10.0 {
		t.Fatalf("Unexpected consensus score: %f", report.ConsensusScore)
	}

	if len(report.Attributions) != 2 {
		t.Fatalf("Expected 2 attributions, got %d", len(report.Attributions))
	}

	if report.SynthesizedBody == "" {
		t.Fatal("Expected synthesized deliverable markdown, got empty string")
	}

	// Verify events sequence
	expectedEvents := []string{"debate_started", "contribution_received", "contribution_received", "critique_completed", "critique_completed", "consensus_synthesized"}
	if len(eventsReceived) != len(expectedEvents) {
		t.Fatalf("Events count mismatch: got %d (%v), want %d", len(eventsReceived), eventsReceived, len(expectedEvents))
	}
}
