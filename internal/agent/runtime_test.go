package agent

import (
	"strings"
	"testing"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/store"
)

func TestRuntimeReadOnlyExecutesAndWriteRequiresApproval(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	rt := NewRuntime(st)
	proj := st.ListProjects()[0]

	// 1. Read-only tool should execute immediately without blocking for manual approval
	readRes, err := rt.RequestExecution(proj.ID, "", "workspace.search_context", map[string]string{"query": "ProviderAdapter"}, "Find adapter spec")
	if err != nil {
		t.Fatalf("read-only tool failed: %v", err)
	}
	if readRes.Status != domain.ApprovalExecuted {
		t.Fatalf("expected status executed for read-only tool, got %s", readRes.Status)
	}
	if !strings.Contains(readRes.Output, "Multi-Provider Adapter Specification") {
		t.Fatalf("expected search match in output, got %q", readRes.Output)
	}

	// 2. Write tool must stop at ApprovalPending until operator approves
	writeReq, err := rt.RequestExecution(proj.ID, "", "workspace.pin_memory_note", map[string]string{
		"title":   "Approved Agent Note",
		"content": "Verified permission gate.",
	}, "Persist session note")
	if err != nil {
		t.Fatalf("request write tool: %v", err)
	}
	if writeReq.Status != domain.ApprovalPending {
		t.Fatalf("expected status pending for write tool, got %s", writeReq.Status)
	}

	// Project should still have only the 2 initial context items prior to approval
	projBefore, _ := st.GetProject(proj.ID)
	if len(projBefore.ContextItems) != 2 {
		t.Fatalf("expected 2 context items before approval, got %d", len(projBefore.ContextItems))
	}

	// Now approve as operator
	resolved, err := rt.ResolveApproval(writeReq.ID, true, "operator_test")
	if err != nil {
		t.Fatalf("resolve approval: %v", err)
	}
	if resolved.Status != domain.ApprovalExecuted {
		t.Fatalf("expected status executed after approval, got %s", resolved.Status)
	}

	projAfter, _ := st.GetProject(proj.ID)
	if len(projAfter.ContextItems) != 3 {
		t.Fatalf("expected 3 context items after approval, got %d", len(projAfter.ContextItems))
	}
}

func TestRuntimeLoopGuardBlocksIdenticalAndPingPongCycles(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	rt := NewRuntime(st)
	proj := st.ListProjects()[0]

	// 1. Two identical calls succeed; the 3rd identical call in the same scope must be blocked by LoopGuard
	args := map[string]string{"query": "ProviderAdapter"}
	for i := 1; i <= 2; i++ {
		if _, err := rt.RequestExecution(proj.ID, "conv-loop-1", "workspace.search_context", args, "repeat check"); err != nil {
			t.Fatalf("call %d should succeed, got: %v", i, err)
		}
	}
	if _, err := rt.RequestExecution(proj.ID, "conv-loop-1", "workspace.search_context", args, "repeat check 3"); err == nil {
		t.Fatalf("expected 3rd identical tool call to be blocked by LoopGuard, got nil")
	}

	// 2. Period-2 ping-pong cycle (A -> B -> A -> B) in a new conversation scope must be blocked on the 4th step
	argsA := map[string]string{"query": "alpha"}
	argsB := map[string]string{"query": "beta"}
	if _, err := rt.RequestExecution(proj.ID, "conv-pingpong", "workspace.search_context", argsA, "step 1"); err != nil {
		t.Fatalf("step 1 failed: %v", err)
	}
	if _, err := rt.RequestExecution(proj.ID, "conv-pingpong", "workspace.search_context", argsB, "step 2"); err != nil {
		t.Fatalf("step 2 failed: %v", err)
	}
	if _, err := rt.RequestExecution(proj.ID, "conv-pingpong", "workspace.search_context", argsA, "step 3"); err != nil {
		t.Fatalf("step 3 failed: %v", err)
	}
	if _, err := rt.RequestExecution(proj.ID, "conv-pingpong", "workspace.search_context", argsB, "step 4"); err == nil {
		t.Fatalf("expected 4th alternating A-B-A-B call to be blocked by ping-pong detector, got nil")
	}
}
