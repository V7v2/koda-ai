package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

func setupTestMCPServer(t *testing.T) (*Server, *store.Store) {
	tmpDir := t.TempDir()
	st, err := store.Open(tmpDir)
	if err != nil {
		t.Fatalf("store.Open failed: %v", err)
	}

	reg := provider.NewRegistry(config.Config{}, nil)
	srv := NewServer(st, reg)
	return srv, st
}

func TestMCPInitialize(t *testing.T) {
	srv, st := setupTestMCPServer(t)
	defer func() { _ = st.Close() }()

	reqJSON := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`
	resp := srv.HandleRequest(context.Background(), []byte(reqJSON))

	if resp == nil {
		t.Fatal("expected non-nil response")
	}
	if resp.Error != nil {
		t.Fatalf("unexpected RPC error: %+v", resp.Error)
	}

	resMap, ok := resp.Result.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", resp.Result)
	}

	if resMap["protocolVersion"] != ProtocolVersion {
		t.Fatalf("expected protocolVersion %s, got %v", ProtocolVersion, resMap["protocolVersion"])
	}
}

func TestMCPToolsListAndCall(t *testing.T) {
	srv, st := setupTestMCPServer(t)
	defer func() { _ = st.Close() }()

	// 1. tools/list
	listReq := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	listResp := srv.HandleRequest(context.Background(), []byte(listReq))
	if listResp.Error != nil {
		t.Fatalf("tools/list error: %+v", listResp.Error)
	}
	resMap := listResp.Result.(map[string]any)
	tools := resMap["tools"].([]ToolDefinition)
	if len(tools) < 4 {
		t.Fatalf("expected at least 4 tools, got %d", len(tools))
	}

	// 2. tools/call koda_add_memory_note
	addReq := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"koda_add_memory_note","arguments":{"title":"MCP Architecture Rule","content":"Verify all protocol schemas with KaTeX and KaTeX bounds","pinned":true}}}`
	addResp := srv.HandleRequest(context.Background(), []byte(addReq))
	if addResp.Error != nil {
		t.Fatalf("tools/call add note error: %+v", addResp.Error)
	}
	addRes := addResp.Result.(map[string]any)
	if addRes["isError"] == true {
		t.Fatalf("expected successful tool call, got error: %+v", addRes)
	}

	// 3. tools/call koda_read_project_context
	readReq := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"koda_read_project_context"}}`
	readResp := srv.HandleRequest(context.Background(), []byte(readReq))
	if readResp.Error != nil {
		t.Fatalf("tools/call read context error: %+v", readResp.Error)
	}
	readRes := readResp.Result.(map[string]any)
	contents := readRes["content"].([]map[string]any)
	if len(contents) == 0 || !strings.Contains(contents[0]["text"].(string), "MCP Architecture Rule") {
		t.Fatalf("expected context to include 'MCP Architecture Rule', got: %+v", contents)
	}

	// 4. tools/call koda_list_providers
	provReq := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"koda_list_providers"}}`
	provResp := srv.HandleRequest(context.Background(), []byte(provReq))
	if provResp.Error != nil {
		t.Fatalf("tools/call list providers error: %+v", provResp.Error)
	}
	provRes := provResp.Result.(map[string]any)
	provContent := provRes["content"].([]map[string]any)
	if !strings.Contains(provContent[0]["text"].(string), "Meta AI") {
		t.Fatalf("expected providers list to include Meta AI, got: %s", provContent[0]["text"])
	}

	// 5. tools/call koda_list_tasks
	tasksReq := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"koda_list_tasks"}}`
	tasksResp := srv.HandleRequest(context.Background(), []byte(tasksReq))
	if tasksResp.Error != nil {
		t.Fatalf("tools/call list tasks error: %+v", tasksResp.Error)
	}
	tasksRes := tasksResp.Result.(map[string]any)
	tasksContent := tasksRes["content"].([]map[string]any)
	if len(tasksContent) == 0 || !strings.Contains(tasksContent[0]["text"].(string), "Project Tasks") {
		t.Fatalf("expected tasks list output, got: %+v", tasksContent)
	}

	// 6. tools/call koda_add_task
	addTaskReq := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"koda_add_task","arguments":{"title":"MCP Verified Task","description":"Task created via MCP JSON-RPC","priority":"high"}}}`
	addTaskResp := srv.HandleRequest(context.Background(), []byte(addTaskReq))
	if addTaskResp.Error != nil {
		t.Fatalf("tools/call add task error: %+v", addTaskResp.Error)
	}

	// 7. tools/call koda_search_project
	searchReq := `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"koda_search_project","arguments":{"query":"MCP Verified Task"}}}`
	searchResp := srv.HandleRequest(context.Background(), []byte(searchReq))
	if searchResp.Error != nil {
		t.Fatalf("tools/call search error: %+v", searchResp.Error)
	}
	searchRes := searchResp.Result.(map[string]any)
	searchContent := searchRes["content"].([]map[string]any)
	if len(searchContent) == 0 || !strings.Contains(searchContent[0]["text"].(string), "MCP Verified Task") {
		t.Fatalf("expected search output to find MCP Verified Task, got: %+v", searchContent)
	}
}

func TestMCPResources(t *testing.T) {
	srv, st := setupTestMCPServer(t)
	defer func() { _ = st.Close() }()

	// Add an item to ensure resources exist
	projs := st.ListProjects()
	projID := projs[0].ID
	_, _ = st.AddContextItem(projID, "Test Memory", domain.ContextKindMemoryNote, "", "Content of test memory", true)

	// 1. resources/list
	listReq := `{"jsonrpc":"2.0","id":10,"method":"resources/list"}`
	listResp := srv.HandleRequest(context.Background(), []byte(listReq))
	if listResp.Error != nil {
		t.Fatalf("resources/list error: %+v", listResp.Error)
	}
	resMap := listResp.Result.(map[string]any)
	resources := resMap["resources"].([]ResourceDefinition)
	if len(resources) == 0 {
		t.Fatal("expected at least 1 resource")
	}

	// 2. resources/read
	uri := resources[0].URI
	readReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "resources/read",
		"params": map[string]any{
			"uri": uri,
		},
	}
	raw, _ := json.Marshal(readReq)
	readResp := srv.HandleRequest(context.Background(), raw)
	if readResp.Error != nil {
		t.Fatalf("resources/read error: %+v", readResp.Error)
	}
	readMap := readResp.Result.(map[string]any)
	contents := readMap["contents"].([]map[string]any)
	if len(contents) == 0 || !strings.Contains(contents[0]["text"].(string), "Test Memory") {
		t.Fatalf("expected read resource text to include 'Test Memory', got: %+v", contents)
	}
}

func TestMCPServeHTTP(t *testing.T) {
	srv, st := setupTestMCPServer(t)
	defer func() { _ = st.Close() }()

	payload := `{"jsonrpc":"2.0","id":"http-1","method":"initialize","params":{}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp JSONRPCResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode JSON-RPC response: %v", err)
	}
	if resp.ID != "http-1" {
		t.Fatalf("expected ID 'http-1', got %v", resp.ID)
	}
}

func TestMCPServeStdio(t *testing.T) {
	srv, st := setupTestMCPServer(t)
	defer func() { _ = st.Close() }()

	input := "{\"jsonrpc\":\"2.0\",\"id\":99,\"method\":\"ping\"}\n"
	inBuf := strings.NewReader(input)
	var outBuf bytes.Buffer

	err := srv.ServeStdio(context.Background(), inBuf, &outBuf)
	if err != nil {
		t.Fatalf("ServeStdio returned error: %v", err)
	}

	outStr := outBuf.String()
	if !strings.Contains(outStr, `"id":99`) || !strings.Contains(outStr, `"result":{}`) {
		t.Fatalf("unexpected stdio output: %q", outStr)
	}
}
