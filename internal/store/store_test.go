package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"kodadev.in/koda/internal/domain"
)

func TestStorePersistenceAndLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	projects := st.ListProjects()
	if len(projects) != 1 {
		t.Fatalf("expected 1 seeded project, got %d", len(projects))
	}

	createdProj, err := st.CreateProject("Koda Mobile Sync", "Sync protocol for iOS/Android", "Follow strict E2EE framing.")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	ctxItem, err := st.AddContextItem(createdProj.ID, "Sync Wire Protocol", domain.ContextKindFileSnippet, "docs/sync.md", "Frame header: magic + version", true)
	if err != nil {
		t.Fatalf("add context item: %v", err)
	}

	conv, err := st.CreateConversation(createdProj.ID, "Drafting Sync Frames", "koda-sandbox", "koda-diagnostic-v1")
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}

	_, err = st.AppendMessage(conv.ID, domain.Message{
		Role:    domain.RoleUser,
		Content: "Verify the sync header layout.",
	})
	if err != nil {
		t.Fatalf("append message: %v", err)
	}

	// Close initial store instance to release directory lock
	if err := st.Close(); err != nil {
		t.Fatalf("close initial store: %v", err)
	}

	// Re-open store from disk to verify atomic persistence
	reloaded, err := Open(dataDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reloaded.Close()

	loadedProj, err := reloaded.GetProject(createdProj.ID)
	if err != nil {
		t.Fatalf("get reloaded project: %v", err)
	}
	if len(loadedProj.ContextItems) != 1 || loadedProj.ContextItems[0].ID != ctxItem.ID {
		t.Fatalf("expected persisted context item, got %+v", loadedProj.ContextItems)
	}

	loadedConv, err := reloaded.GetConversation(conv.ID)
	if err != nil || len(loadedConv.Messages) != 1 {
		t.Fatalf("expected 1 persisted message in conversation, got %+v (err=%v)", loadedConv, err)
	}

	// Test cascading project deletion
	if err := reloaded.DeleteProject(createdProj.ID); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	if _, err := reloaded.GetConversation(conv.ID); err != ErrNotFound {
		t.Fatalf("expected cascading delete of conversation, got err=%v", err)
	}
}

func TestRoutingPreferencesPersistence(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	prefs := st.GetRoutingPreferences()
	if prefs.DefaultCodingPolicy != domain.CodingPolicyAskEachTime {
		t.Fatalf("expected default coding selection 'ask_each_time', got %q", prefs.DefaultCodingPolicy)
	}
	if prefs.MultiModelCollaboration {
		t.Fatalf("expected multi-model collaboration off by default, got true")
	}

	updated := prefs
	updated.DefaultCodingPolicy = domain.CodingPolicyAssignedProvider
	if updated.ProviderAssignments == nil {
		updated.ProviderAssignments = make(map[domain.TaskCategory]string)
	}
	updated.ProviderAssignments[domain.TaskCategoryCoding] = "google-gemini"
	updated.MultiModelCollaboration = true

	if err := st.UpdateRoutingPreferences(updated); err != nil {
		t.Fatalf("update routing preferences: %v", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	reloaded, err := Open(dataDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reloaded.Close()

	got := reloaded.GetRoutingPreferences()
	if got.DefaultCodingPolicy != domain.CodingPolicyAssignedProvider {
		t.Fatalf("expected persisted coding selection 'assigned_provider', got %q", got.DefaultCodingPolicy)
	}
	if got.ProviderAssignments[domain.TaskCategoryCoding] != "google-gemini" {
		t.Fatalf("unexpected persisted assigned coding provider: %+v", got)
	}
	if !got.MultiModelCollaboration {
		t.Fatalf("expected persisted multi-model collaboration true")
	}
}

func TestFreshWorkspaceRoutingDefaultsAndImmutability(t *testing.T) {
	freshDir := t.TempDir()
	st, err := Open(freshDir)
	if err != nil {
		t.Fatalf("open fresh store: %v", err)
	}

	// 1. Fresh workspace receives the exact canonical defaults
	prefs1 := st.GetRoutingPreferences()
	if prefs1.DefaultCodingPolicy != domain.CodingPolicyAskEachTime {
		t.Fatalf("expected DefaultCodingPolicy 'ask_each_time', got %q", prefs1.DefaultCodingPolicy)
	}
	if prefs1.MultiModelCollaboration {
		t.Fatalf("expected MultiModelCollaboration false on fresh workspace, got true")
	}
	if prefs1.ProviderAssignments[domain.TaskCategoryCoding] != "" {
		t.Fatalf("expected empty coding assignment (enforcing ask_each_time), got %q", prefs1.ProviderAssignments[domain.TaskCategoryCoding])
	}
	if prefs1.ProviderAssignments[domain.TaskCategoryGeneral] != "gemini" {
		t.Fatalf("expected general assignment 'gemini', got %q", prefs1.ProviderAssignments[domain.TaskCategoryGeneral])
	}

	// 2. Reading preferences does not mutate them or advance UpdatedAt
	prefs2 := st.GetRoutingPreferences()
	if prefs1.DefaultCodingPolicy != prefs2.DefaultCodingPolicy ||
		prefs1.MultiModelCollaboration != prefs2.MultiModelCollaboration ||
		!prefs1.UpdatedAt.Equal(prefs2.UpdatedAt) {
		t.Fatalf("reading preferences mutated state: before=%+v, after=%+v", prefs1, prefs2)
	}

	// 3. User updates persist and survive a store restart
	updated := prefs1
	updated.DefaultCodingPolicy = domain.CodingPolicyAssignedProvider
	updated.MultiModelCollaboration = true
	updated.ProviderAssignments[domain.TaskCategoryCoding] = "deepseek"
	if err := st.UpdateRoutingPreferences(updated); err != nil {
		t.Fatalf("update preferences: %v", err)
	}

	// Close store and reopen from disk
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	reopened, err := Open(freshDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()

	reloadedPrefs := reopened.GetRoutingPreferences()
	if reloadedPrefs.DefaultCodingPolicy != domain.CodingPolicyAssignedProvider {
		t.Fatalf("expected persisted 'assigned_provider', got %q", reloadedPrefs.DefaultCodingPolicy)
	}
	if !reloadedPrefs.MultiModelCollaboration {
		t.Fatalf("expected persisted multiModelCollaboration true")
	}
	if reloadedPrefs.ProviderAssignments[domain.TaskCategoryCoding] != "deepseek" {
		t.Fatalf("expected persisted coding assignment 'deepseek', got %q", reloadedPrefs.ProviderAssignments[domain.TaskCategoryCoding])
	}

	// 4. A separate fresh workspace never inherits values from the first workspace
	isolatedDir := t.TempDir()
	isolatedStore, err := Open(isolatedDir)
	if err != nil {
		t.Fatalf("open isolated store: %v", err)
	}
	defer isolatedStore.Close()

	isolatedPrefs := isolatedStore.GetRoutingPreferences()
	if isolatedPrefs.DefaultCodingPolicy != domain.CodingPolicyAskEachTime {
		t.Fatalf("isolated fresh workspace inherited unexpected coding policy: %q", isolatedPrefs.DefaultCodingPolicy)
	}
	if isolatedPrefs.MultiModelCollaboration {
		t.Fatalf("isolated fresh workspace inherited unexpected multi-model collaboration true")
	}
}

func TestTaskManagementAndIsolation(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// 1. Verify seeded tasks in default project
	tasks, err := st.ListTasks("proj_genesis01")
	if err != nil {
		t.Fatalf("list seeded tasks: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 seeded tasks, got %d", len(tasks))
	}

	// 2. Add task to proj_genesis01
	newTask, err := st.AddTask("proj_genesis01", "Audit crypto token entropy", "Check 256-bit CSPRNG in session generator", domain.TaskPriorityHigh)
	if err != nil {
		t.Fatalf("add task: %v", err)
	}
	if newTask.Status != domain.TaskStatusPending {
		t.Fatalf("expected initial status 'pending', got %q", newTask.Status)
	}

	// 3. Create second project and verify task isolation
	proj2, err := st.CreateProject("Second Project", "Isolated workspace", "No shared state")
	if err != nil {
		t.Fatalf("create second project: %v", err)
	}

	proj2Tasks, err := st.ListTasks(proj2.ID)
	if err != nil {
		t.Fatalf("list proj2 tasks: %v", err)
	}
	if len(proj2Tasks) != 0 {
		t.Fatalf("expected 0 tasks in fresh proj2, got %d", len(proj2Tasks))
	}

	// Proj2 cannot update or delete proj1's task
	newStatus := domain.TaskStatusCompleted
	_, err = st.UpdateTask(proj2.ID, newTask.ID, nil, nil, &newStatus, nil)
	if err == nil {
		t.Fatalf("expected cross-project update to fail with ErrNotFound, but succeeded")
	}
	err = st.DeleteTask(proj2.ID, newTask.ID)
	if err == nil {
		t.Fatalf("expected cross-project delete to fail with ErrNotFound, but succeeded")
	}

	// Valid update in proj_genesis01
	updatedTask, err := st.UpdateTask("proj_genesis01", newTask.ID, nil, nil, &newStatus, nil)
	if err != nil {
		t.Fatalf("valid update task: %v", err)
	}
	if updatedTask.Status != domain.TaskStatusCompleted {
		t.Fatalf("expected status 'completed', got %q", updatedTask.Status)
	}

	// Delete task
	if err := st.DeleteTask("proj_genesis01", newTask.ID); err != nil {
		t.Fatalf("delete task: %v", err)
	}
	tasksAfterDelete, err := st.ListTasks("proj_genesis01")
	if err != nil {
		t.Fatalf("list tasks after delete: %v", err)
	}
	if len(tasksAfterDelete) != 2 {
		t.Fatalf("expected 2 tasks after deletion, got %d", len(tasksAfterDelete))
	}
}

func TestProjectWorkspaceSearch(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Search for "entropy" (not present yet)
	resEmpty, err := st.SearchProject("proj_genesis01", "entropy")
	if err != nil {
		t.Fatalf("search empty: %v", err)
	}
	if resEmpty.Total != 0 {
		t.Fatalf("expected 0 results, got %d", resEmpty.Total)
	}

	// Add note with keyword "entropy"
	_, err = st.AddContextItem("proj_genesis01", "High Entropy Secrets", domain.ContextKindMemoryNote, "", "Use CSPRNG for session entropy", true)
	if err != nil {
		t.Fatalf("add context item: %v", err)
	}

	// Add task with keyword "entropy"
	_, err = st.AddTask("proj_genesis01", "Entropy Audit Task", "Verify entropy pool", domain.TaskPriorityMedium)
	if err != nil {
		t.Fatalf("add task: %v", err)
	}

	// Search for "entropy"
	res, err := st.SearchProject("proj_genesis01", "entropy")
	if err != nil {
		t.Fatalf("search entropy: %v", err)
	}
	if res.Total < 2 {
		t.Fatalf("expected at least 2 results for 'entropy', got %d", res.Total)
	}

	foundContext := false
	foundTask := false
	for _, item := range res.Results {
		if item.Type == domain.SearchResultContextItem {
			foundContext = true
		}
		if item.Type == domain.SearchResultTask {
			foundTask = true
		}
	}
	if !foundContext || !foundTask {
		t.Fatalf("expected both context and task search matches, foundContext=%v, foundTask=%v", foundContext, foundTask)
	}
}

func TestProjectExport(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	archive, err := st.ExportProjectArchive("proj_genesis01")
	if err != nil {
		t.Fatalf("export archive: %v", err)
	}
	if archive.Project.ID != "proj_genesis01" {
		t.Fatalf("expected proj_genesis01, got %q", archive.Project.ID)
	}
	if archive.ContextItemCount < 2 {
		t.Fatalf("expected at least 2 context items in archive, got %d", archive.ContextItemCount)
	}
	if archive.TaskCount < 2 {
		t.Fatalf("expected at least 2 tasks in archive, got %d", archive.TaskCount)
	}

	md, err := st.ExportProjectMarkdown("proj_genesis01")
	if err != nil {
		t.Fatalf("export markdown: %v", err)
	}
	if len(md) < 100 {
		t.Fatalf("expected non-trivial markdown archive, got %d bytes", len(md))
	}
}

func TestStoreCorruptionRecovery(t *testing.T) {
	// 1. Recovery from .bak when primary file is corrupted
	t.Run("RecoverFromBackup", func(t *testing.T) {
		dir := t.TempDir()
		st, err := Open(dir)
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		// Create a custom project
		proj, err := st.CreateProject("Recovery Test Project", "Test Description", "System prompt")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		// Close store to release lock
		if err := st.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}

		// Verify workspace_state.json and workspace_state.json.bak exist
		statePath := filepath.Join(dir, "workspace_state.json")
		bakPath := filepath.Join(dir, "workspace_state.json.bak")
		if _, err := os.Stat(bakPath); err != nil {
			t.Fatalf("expected .bak file to exist: %v", err)
		}

		// Intentionally corrupt the primary state file
		if err := os.WriteFile(statePath, []byte(`{"corrupted_json": [truncated...`), 0o600); err != nil {
			t.Fatalf("write corrupted state: %v", err)
		}

		// Re-open store: should automatically recover from .bak
		st2, err := Open(dir)
		if err != nil {
			t.Fatalf("failed to open store with corrupted state: %v", err)
		}
		defer func() { _ = st2.Close() }()

		// Verify the project survived
		p2, err := st2.GetProject(proj.ID)
		if err != nil {
			t.Fatalf("expected project %s to survive corruption recovery, got error: %v", proj.ID, err)
		}
		if p2.Name != "Recovery Test Project" {
			t.Fatalf("expected project name 'Recovery Test Project', got %q", p2.Name)
		}

		// Verify quarantine file was created
		matches, err := filepath.Glob(filepath.Join(dir, "workspace_state.corrupt.*.json"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("expected quarantined corrupt file, found: %v (err: %v)", matches, err)
		}
	})

	// 2. Safe quarantine and fresh seed when primary is corrupted and no .bak exists
	t.Run("QuarantineAndFreshSeedWhenNoBackup", func(t *testing.T) {
		dir := t.TempDir()
		statePath := filepath.Join(dir, "workspace_state.json")
		// Write invalid JSON directly without prior store open
		if err := os.WriteFile(statePath, []byte(`malformed non-json content`), 0o600); err != nil {
			t.Fatalf("write malformed file: %v", err)
		}

		st, err := Open(dir)
		if err != nil {
			t.Fatalf("expected Open to recover by quarantining and seeding fresh workspace, got: %v", err)
		}
		defer func() { _ = st.Close() }()

		// Verify default workspace seeded
		projs := st.ListProjects()
		if len(projs) == 0 {
			t.Fatalf("expected at least 1 default seeded project after recovery")
		}

		// Verify quarantine file exists
		matches, err := filepath.Glob(filepath.Join(dir, "workspace_state.corrupt.*.json"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("expected quarantined corrupt file, found: %v (err: %v)", matches, err)
		}
	})
}

func TestExportAndImportSnapshotRoundTrip(t *testing.T) {
	dir1 := t.TempDir()
	st1, err := Open(dir1)
	if err != nil {
		t.Fatalf("open store 1: %v", err)
	}

	p, err := st1.CreateProject("Snapshot Project", "Testing snapshots", "Follow instructions")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	snap, err := st1.ExportSnapshot()
	if err != nil {
		t.Fatalf("export snapshot: %v", err)
	}
	_ = st1.Close()

	// Import snapshot into a brand new fresh store
	dir2 := t.TempDir()
	st2, err := Open(dir2)
	if err != nil {
		t.Fatalf("open store 2: %v", err)
	}
	defer st2.Close()

	if err := st2.ImportSnapshot(snap); err != nil {
		t.Fatalf("import snapshot failed: %v", err)
	}

	restored, err := st2.GetProject(p.ID)
	if err != nil {
		t.Fatalf("get restored project: %v", err)
	}
	if restored.Name != "Snapshot Project" {
		t.Fatalf("restored project name mismatch: got %q, want 'Snapshot Project'", restored.Name)
	}
}

func TestExecutionTaskAccountOwnershipAndIsolation(t *testing.T) {
	dataDir := t.TempDir()
	st, err := Open(dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	accountA := "koda_usr_account_alpha"
	accountB := "koda_usr_account_bravo"

	// 1. Account A creates a task
	taskA, err := st.CreateExecutionTask(accountA, domain.Task{
		Objective: "Run company DevOps audit",
		Role:      "DevOps",
		ModelID:   "gemini-2.5-pro",
	})
	if err != nil {
		t.Fatalf("account A create task: %v", err)
	}
	if taskA.ID == "" {
		t.Fatalf("expected non-empty task ID")
	}
	if taskA.OwnerID != accountA {
		t.Fatalf("expected owner %s, got %s", accountA, taskA.OwnerID)
	}
	if taskA.Status != "created" {
		t.Fatalf("expected initial status created, got %s", taskA.Status)
	}

	// 2. Account A reading its own task
	readA, err := st.GetExecutionTask(accountA, taskA.ID)
	if err != nil {
		t.Fatalf("account A read task: %v", err)
	}
	if readA.ID != taskA.ID || readA.Objective != taskA.Objective {
		t.Fatalf("mismatched task retrieved by Account A: %+v", readA)
	}

	// 3. Account B being unable to read Account A's task
	_, err = st.GetExecutionTask(accountB, taskA.ID)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized when Account B reads Account A's task, got: %v", err)
	}

	// 4. Account B cannot see Account A's task in ListExecutionTasks
	listB, err := st.ListExecutionTasks(accountB)
	if err != nil {
		t.Fatalf("account B list tasks: %v", err)
	}
	if len(listB) != 0 {
		t.Fatalf("expected 0 tasks for Account B, got %d", len(listB))
	}

	listA, err := st.ListExecutionTasks(accountA)
	if err != nil {
		t.Fatalf("account A list tasks: %v", err)
	}
	if len(listA) != 1 || listA[0].ID != taskA.ID {
		t.Fatalf("expected 1 task for Account A matching taskA, got: %+v", listA)
	}

	// 5. Account B being unable to modify Account A's task
	_, err = st.UpdateExecutionTask(accountB, taskA.ID, func(t *domain.Task) {
		t.Status = "running"
	})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized when Account B updates Account A's task, got: %v", err)
	}

	// 6. Account B being unable to cancel Account A's task
	_, err = st.CancelExecutionTask(accountB, taskA.ID, "malicious cancel attempt")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized when Account B cancels Account A's task, got: %v", err)
	}

	// Verify task is still in created status
	readAAfterTamper, err := st.GetExecutionTask(accountA, taskA.ID)
	if err != nil {
		t.Fatalf("account A read after tampering: %v", err)
	}
	if readAAfterTamper.Status != "created" {
		t.Fatalf("expected task status to remain 'created', got %s", readAAfterTamper.Status)
	}

	// 7. Account A updating its own task
	updatedA, err := st.UpdateExecutionTask(accountA, taskA.ID, func(t *domain.Task) {
		t.Status = "running"
		t.Log = append(t.Log, "Task execution initiated")
		// Attempt malicious self-reassignment of owner inside callback
		t.OwnerID = "koda_usr_account_charlie"
	})
	if err != nil {
		t.Fatalf("account A update task: %v", err)
	}
	if updatedA.Status != "running" || len(updatedA.Log) != 1 {
		t.Fatalf("unexpected updated task state: %+v", updatedA)
	}
	if updatedA.OwnerID != accountA {
		t.Fatalf("owner was reassigned inside callback! got %s, want %s", updatedA.OwnerID, accountA)
	}

	// 8. Persistence and ownership surviving Store reload
	_ = st.Close()

	reloadedStore, err := Open(dataDir)
	if err != nil {
		t.Fatalf("reopen store from %s: %v", dataDir, err)
	}
	defer reloadedStore.Close()

	reloadedA, err := reloadedStore.GetExecutionTask(accountA, taskA.ID)
	if err != nil {
		t.Fatalf("reloaded store read task for Account A: %v", err)
	}
	if reloadedA.OwnerID != accountA || reloadedA.Status != "running" {
		t.Fatalf("reloaded task state invalid: %+v", reloadedA)
	}

	// Account B still rejected after reload
	_, err = reloadedStore.GetExecutionTask(accountB, taskA.ID)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized after reload when Account B reads Account A's task, got: %v", err)
	}

	// 9. Concurrent operations preserving ownership
	var wg sync.WaitGroup
	errCh := make(chan error, 40)
	for i := 0; i < 20; i++ {
		wg.Add(2)
		// Account A concurrent updates
		go func(idx int) {
			defer wg.Done()
			_, uErr := reloadedStore.UpdateExecutionTask(accountA, taskA.ID, func(t *domain.Task) {
				t.Log = append(t.Log, fmt.Sprintf("Log entry %d", idx))
			})
			if uErr != nil {
				errCh <- fmt.Errorf("concurrent update A: %w", uErr)
			}
		}(i)

		// Account B concurrent unauthorized attempts
		go func(idx int) {
			defer wg.Done()
			_, uErr := reloadedStore.UpdateExecutionTask(accountB, taskA.ID, func(t *domain.Task) {
				t.Status = "hijacked"
			})
			if !errors.Is(uErr, ErrUnauthorized) {
				errCh <- fmt.Errorf("expected ErrUnauthorized for B, got %v", uErr)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)

	for cErr := range errCh {
		t.Fatal(cErr)
	}

	finalA, err := reloadedStore.GetExecutionTask(accountA, taskA.ID)
	if err != nil {
		t.Fatalf("get final task: %v", err)
	}
	if finalA.OwnerID != accountA {
		t.Fatalf("final task owner corrupted: %s", finalA.OwnerID)
	}
	if finalA.Status != "running" {
		t.Fatalf("final task status hijacked: %s", finalA.Status)
	}
	if len(finalA.Log) != 21 { // 1 initial + 20 concurrent
		t.Fatalf("expected 21 log entries, got %d", len(finalA.Log))
	}
}
