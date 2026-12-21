package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"kodadev.in/koda/internal/domain"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/store"
)

const ProtocolVersion = "2024-11-05"

// JSONRPCRequest represents a standard JSON-RPC 2.0 request payload.
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// JSONRPCResponse represents a standard JSON-RPC 2.0 response payload.
type JSONRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id,omitempty"`
	Result  any           `json:"result,omitempty"`
	Error   *JSONRPCError `json:"error,omitempty"`
}

// JSONRPCError defines standard error structures.
type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ToolDefinition matches the MCP tools/list schema.
type ToolDefinition struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema InputSchema `json:"inputSchema"`
}

// InputSchema defines JSON-schema parameters for MCP tools.
type InputSchema struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties"`
	Required   []string       `json:"required,omitempty"`
}

// ResourceDefinition matches the MCP resources/list schema.
type ResourceDefinition struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
}

// Server provides an official Model Context Protocol (MCP 2024-11-05) interface into Koda.
// Compatible AI clients (e.g. Gemini custom apps, Claude Desktop, Cursor) connect to Koda to read project context and invoke tools.
type Server struct {
	store    *store.Store
	registry *provider.Registry
	mu       sync.RWMutex
}

// NewServer constructs an MCP Server instance bound to Koda's store and provider registry.
func NewServer(st *store.Store, reg *provider.Registry) *Server {
	return &Server{
		store:    st,
		registry: reg,
	}
}

// HandleRequest processes a single JSON-RPC message and returns the appropriate response.
func (s *Server) HandleRequest(ctx context.Context, raw []byte) *JSONRPCResponse {
	var req JSONRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &JSONRPCResponse{
			JSONRPC: "2.0",
			Error: &JSONRPCError{
				Code:    -32700,
				Message: "Parse error: " + err.Error(),
			},
		}
	}

	// Notifications have no ID and do not return responses
	isNotification := req.ID == nil

	var result any
	var rpcErr *JSONRPCError

	switch req.Method {
	case "initialize":
		result = map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": false,
				},
				"resources": map[string]any{
					"subscribe":   false,
					"listChanged": false,
				},
			},
			"serverInfo": map[string]any{
				"name":    "koda-genesis-mcp",
				"version": "0.1.0",
			},
		}

	case "notifications/initialized":
		return nil

	case "ping":
		result = map[string]any{}

	case "tools/list":
		result = map[string]any{
			"tools": s.listTools(),
		}

	case "tools/call":
		res, err := s.callTool(ctx, req.Params)
		if err != nil {
			result = map[string]any{
				"content": []map[string]any{
					{
						"type": "text",
						"text": "Tool error: " + err.Error(),
					},
				},
				"isError": true,
			}
		} else {
			result = res
		}

	case "resources/list":
		result = map[string]any{
			"resources": s.listResources(),
		}

	case "resources/read":
		res, err := s.readResource(ctx, req.Params)
		if err != nil {
			rpcErr = &JSONRPCError{
				Code:    -32602,
				Message: err.Error(),
			}
		} else {
			result = res
		}

	default:
		rpcErr = &JSONRPCError{
			Code:    -32601,
			Message: fmt.Sprintf("Method %q not found", req.Method),
		}
	}

	if isNotification {
		return nil
	}

	return &JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
		Error:   rpcErr,
	}
}

func (s *Server) listTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "koda_read_project_context",
			Description: "Read active project instructions, memory notes, and architectural pins from Koda's persistent workspace.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]any{
					"projectId": map[string]any{
						"type":        "string",
						"description": "Optional project ID. If omitted, the default active project is used.",
					},
				},
			},
		},
		{
			Name:        "koda_add_memory_note",
			Description: "Add a new persistent memory note or architectural constraint to Koda's project context.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]any{
					"projectId": map[string]any{
						"type":        "string",
						"description": "Optional project ID. Defaults to active project.",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Concise title describing the memory note or decision.",
					},
					"content": map[string]any{
						"type":        "string",
						"description": "Full text of the memory note, rule, or architecture context.",
					},
					"pinned": map[string]any{
						"type":        "boolean",
						"description": "Whether to pin this context item for automated prompt assembly into model turns.",
					},
				},
				Required: []string{"title", "content"},
			},
		},
		{
			Name:        "koda_list_projects",
			Description: "List all sovereign projects managed by Koda with their IDs and names.",
			InputSchema: InputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		{
			Name:        "koda_list_providers",
			Description: "Inspect the 12 AI provider ecosystems supported in Koda and their active connection states.",
			InputSchema: InputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		{
			Name:        "koda_snapshot_audit",
			Description: "Retrieve the recent security audit digest of authorized actions and tool executions in Koda.",
			InputSchema: InputSchema{
				Type:       "object",
				Properties: map[string]any{},
			},
		},
		{
			Name:        "koda_list_tasks",
			Description: "List all actionable tasks, action items, and work milestones for a project in Koda.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]any{
					"projectId": map[string]any{
						"type":        "string",
						"description": "Optional project ID. Defaults to active project.",
					},
				},
			},
		},
		{
			Name:        "koda_add_task",
			Description: "Create a new actionable task item in Koda project workspace.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]any{
					"projectId": map[string]any{
						"type":        "string",
						"description": "Optional project ID. Defaults to active project.",
					},
					"title": map[string]any{
						"type":        "string",
						"description": "Actionable title of the task.",
					},
					"description": map[string]any{
						"type":        "string",
						"description": "Optional detailed instructions or acceptance criteria.",
					},
					"priority": map[string]any{
						"type":        "string",
						"description": "Priority tier: low, medium, or high.",
					},
				},
				Required: []string{"title"},
			},
		},
		{
			Name:        "koda_update_task_status",
			Description: "Update the lifecycle status of a task in Koda (pending, in_progress, completed).",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]any{
					"projectId": map[string]any{
						"type":        "string",
						"description": "Optional project ID. Defaults to active project.",
					},
					"taskId": map[string]any{
						"type":        "string",
						"description": "The ID of the task to update.",
					},
					"status": map[string]any{
						"type":        "string",
						"description": "New status: pending, in_progress, or completed.",
					},
				},
				Required: []string{"taskId", "status"},
			},
		},
		{
			Name:        "koda_search_project",
			Description: "Perform a fast, deterministic local search across project notes, tasks, and conversations without requiring an external AI model.",
			InputSchema: InputSchema{
				Type: "object",
				Properties: map[string]any{
					"projectId": map[string]any{
						"type":        "string",
						"description": "Optional project ID. Defaults to active project.",
					},
					"query": map[string]any{
						"type":        "string",
						"description": "Search keyword or phrase.",
					},
				},
				Required: []string{"query"},
			},
		},
	}
}

func (s *Server) callTool(ctx context.Context, rawParams json.RawMessage) (any, error) {
	var callParams struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &callParams); err != nil {
		return nil, fmt.Errorf("invalid tool call parameters: %w", err)
	}

	switch callParams.Name {
	case "koda_read_project_context":
		projID := s.resolveProjectID(callParams.Arguments)
		proj, err := s.store.GetProject(projID)
		if err != nil {
			return nil, fmt.Errorf("failed to get project: %w", err)
		}
		sysPrompt, pinned, estTokens := provider.AssembleProjectContext(proj)
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("=== Koda Project Context: %s (Est. %d tokens) ===\n\n", proj.Name, estTokens))
		sb.WriteString("System Instructions Prefix:\n")
		sb.WriteString(sysPrompt)
		sb.WriteString("\n\nPinned Items:\n")
		for i, item := range pinned {
			sb.WriteString(fmt.Sprintf("%d. [%s] %s: %s\n", i+1, item.Kind, item.Title, item.Content))
		}
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": sb.String(),
				},
			},
			"isError": false,
		}, nil

	case "koda_add_memory_note":
		projID := s.resolveProjectID(callParams.Arguments)
		title, _ := callParams.Arguments["title"].(string)
		content, _ := callParams.Arguments["content"].(string)
		pinned := true
		if p, ok := callParams.Arguments["pinned"].(bool); ok {
			pinned = p
		}

		if strings.TrimSpace(title) == "" || strings.TrimSpace(content) == "" {
			return nil, fmt.Errorf("title and content are required")
		}

		item, err := s.store.AddContextItem(projID, title, domain.ContextKindMemoryNote, "", content, pinned)
		if err != nil {
			return nil, fmt.Errorf("failed to save memory note: %w", err)
		}
		s.store.RecordAudit("mcp_client", "project.context.add_note", item.ID, fmt.Sprintf("Added memory note %q via MCP", title))
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": fmt.Sprintf("Successfully added memory note: ID=%s, Title=%q, Pinned=%v", item.ID, item.Title, item.Pinned),
				},
			},
			"isError": false,
		}, nil

	case "koda_list_projects":
		projects := s.store.ListProjects()
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Total Projects: %d\n\n", len(projects)))
		for _, p := range projects {
			sb.WriteString(fmt.Sprintf("- %s (ID: %s, Context items: %d)\n", p.Name, p.ID, len(p.ContextItems)))
		}
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": sb.String(),
				},
			},
			"isError": false,
		}, nil

	case "koda_list_providers":
		if s.registry == nil {
			return nil, fmt.Errorf("provider registry not available")
		}
		ecosystems := s.registry.ListTargetEcosystems()
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("12 Target Ecosystems in Koda:\n\n"))
		for _, eco := range ecosystems {
			sb.WriteString(fmt.Sprintf("#%d %s: state=%s, auth=%s, host=%s\n",
				eco.TargetEcosystemNumber, eco.Name, eco.ConnectionState, eco.OfficialAuthMethod, eco.EndpointHost))
		}
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": sb.String(),
				},
			},
			"isError": false,
		}, nil

	case "koda_snapshot_audit":
		events := s.store.ListAuditEvents(20)
		var sb strings.Builder
		sb.WriteString("Recent Security Audit Events (Most Recent 20):\n\n")
		for _, ev := range events {
			sb.WriteString(fmt.Sprintf("[%s] %s -> %s: %s\n",
				ev.Timestamp.Format(time.RFC3339), ev.Actor, ev.Action, ev.Summary))
		}
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": sb.String(),
				},
			},
			"isError": false,
		}, nil

	case "koda_list_tasks":
		projID := s.resolveProjectID(callParams.Arguments)
		tasks, err := s.store.ListTasks(projID)
		if err != nil {
			return nil, fmt.Errorf("failed to list tasks: %w", err)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("=== Project Tasks: %s (%d items) ===\n\n", projID, len(tasks)))
		if len(tasks) == 0 {
			sb.WriteString("No tasks recorded for this project.\n")
		} else {
			for _, t := range tasks {
				box := "[ ]"
				if t.Status == domain.TaskStatusCompleted {
					box = "[x]"
				} else if t.Status == domain.TaskStatusInProgress {
					box = "[/]"
				}
				sb.WriteString(fmt.Sprintf("- %s %s (ID: %s, Priority: %s, Status: %s)\n", box, t.Title, t.ID, t.Priority, t.Status))
				if t.Description != "" {
					sb.WriteString(fmt.Sprintf("    %s\n", t.Description))
				}
			}
		}
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": sb.String(),
				},
			},
			"isError": false,
		}, nil

	case "koda_add_task":
		projID := s.resolveProjectID(callParams.Arguments)
		title, _ := callParams.Arguments["title"].(string)
		desc, _ := callParams.Arguments["description"].(string)
		prioStr, _ := callParams.Arguments["priority"].(string)
		prio := domain.TaskPriorityMedium
		if prioStr == "high" {
			prio = domain.TaskPriorityHigh
		} else if prioStr == "low" {
			prio = domain.TaskPriorityLow
		}
		if strings.TrimSpace(title) == "" {
			return nil, fmt.Errorf("title is required")
		}
		task, err := s.store.AddTask(projID, title, desc, prio)
		if err != nil {
			return nil, fmt.Errorf("failed to add task: %w", err)
		}
		s.store.RecordAudit("mcp_client", "project.task.add", task.ID, fmt.Sprintf("Added task %q via MCP", title))
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": fmt.Sprintf("Successfully created task: ID=%s, Title=%q, Priority=%s, Status=%s", task.ID, task.Title, task.Priority, task.Status),
				},
			},
			"isError": false,
		}, nil

	case "koda_update_task_status":
		projID := s.resolveProjectID(callParams.Arguments)
		taskID, _ := callParams.Arguments["taskId"].(string)
		statusStr, _ := callParams.Arguments["status"].(string)
		if strings.TrimSpace(taskID) == "" || strings.TrimSpace(statusStr) == "" {
			return nil, fmt.Errorf("taskId and status are required")
		}
		status := domain.TaskStatus(statusStr)
		task, err := s.store.UpdateTask(projID, taskID, nil, nil, &status, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to update task: %w", err)
		}
		s.store.RecordAudit("mcp_client", "project.task.update", task.ID, fmt.Sprintf("Updated task %s status to %s via MCP", taskID, status))
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": fmt.Sprintf("Task %s updated to status %q", task.ID, task.Status),
				},
			},
			"isError": false,
		}, nil

	case "koda_search_project":
		projID := s.resolveProjectID(callParams.Arguments)
		query, _ := callParams.Arguments["query"].(string)
		if strings.TrimSpace(query) == "" {
			return nil, fmt.Errorf("query is required")
		}
		results, err := s.store.SearchProject(projID, query)
		if err != nil {
			return nil, fmt.Errorf("failed to search project: %w", err)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("=== Search Results for %q in %s (%d matches) ===\n\n", query, projID, results.Total))
		if results.Total == 0 {
			sb.WriteString("No matches found across project context, tasks, or conversations.\n")
		} else {
			for i, r := range results.Results {
				sb.WriteString(fmt.Sprintf("%d. [%s] %s (Score: %d)\n", i+1, strings.ToUpper(string(r.Type)), r.Title, r.Score))
				sb.WriteString(fmt.Sprintf("   Details: %s\n", r.Details))
				sb.WriteString(fmt.Sprintf("   Snippet: %s\n\n", r.Snippet))
			}
		}
		return map[string]any{
			"content": []map[string]any{
				{
					"type": "text",
					"text": sb.String(),
				},
			},
			"isError": false,
		}, nil

	default:
		return nil, fmt.Errorf("unknown tool %q", callParams.Name)
	}
}

func (s *Server) listResources() []ResourceDefinition {
	projects := s.store.ListProjects()
	var out []ResourceDefinition
	for _, p := range projects {
		out = append(out, ResourceDefinition{
			URI:         fmt.Sprintf("koda://projects/%s/context", p.ID),
			Name:        fmt.Sprintf("Project Context: %s", p.Name),
			Description: fmt.Sprintf("Active system instructions and pinned notes for %s", p.Name),
			MIMEType:    "text/plain",
		})
		out = append(out, ResourceDefinition{
			URI:         fmt.Sprintf("koda://projects/%s/tasks", p.ID),
			Name:        fmt.Sprintf("Project Tasks: %s", p.Name),
			Description: fmt.Sprintf("Actionable tasks and work items for %s", p.Name),
			MIMEType:    "text/plain",
		})
	}
	out = append(out, ResourceDefinition{
		URI:         "koda://workspace/audit",
		Name:        "Security Audit Log",
		Description: "Recent security-relevant workspace actions and tool executions",
		MIMEType:    "text/plain",
	})
	return out
}

func (s *Server) readResource(ctx context.Context, rawParams json.RawMessage) (any, error) {
	var readParams struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(rawParams, &readParams); err != nil {
		return nil, fmt.Errorf("invalid resource read parameters: %w", err)
	}

	if strings.HasPrefix(readParams.URI, "koda://projects/") && strings.HasSuffix(readParams.URI, "/context") {
		projID := strings.TrimSuffix(strings.TrimPrefix(readParams.URI, "koda://projects/"), "/context")
		proj, err := s.store.GetProject(projID)
		if err != nil {
			return nil, fmt.Errorf("project not found: %w", err)
		}
		sysPrompt, pinned, _ := provider.AssembleProjectContext(proj)
		var sb strings.Builder
		sb.WriteString(sysPrompt)
		for _, item := range pinned {
			sb.WriteString(fmt.Sprintf("\n\n---\n### %s (%s)\n%s\n", item.Title, item.Kind, item.Content))
		}
		return map[string]any{
			"contents": []map[string]any{
				{
					"uri":      readParams.URI,
					"mimeType": "text/plain",
					"text":     sb.String(),
				},
			},
		}, nil
	}

	if strings.HasPrefix(readParams.URI, "koda://projects/") && strings.HasSuffix(readParams.URI, "/tasks") {
		projID := strings.TrimSuffix(strings.TrimPrefix(readParams.URI, "koda://projects/"), "/tasks")
		tasks, err := s.store.ListTasks(projID)
		if err != nil {
			return nil, fmt.Errorf("failed to list tasks: %w", err)
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("=== Project Tasks for %s (%d items) ===\n\n", projID, len(tasks)))
		for _, t := range tasks {
			box := "[ ]"
			if t.Status == domain.TaskStatusCompleted {
				box = "[x]"
			} else if t.Status == domain.TaskStatusInProgress {
				box = "[/]"
			}
			sb.WriteString(fmt.Sprintf("- %s %s [%s, %s]\n", box, t.Title, t.Priority, t.Status))
			if t.Description != "" {
				sb.WriteString(fmt.Sprintf("    %s\n", t.Description))
			}
		}
		return map[string]any{
			"contents": []map[string]any{
				{
					"uri":      readParams.URI,
					"mimeType": "text/plain",
					"text":     sb.String(),
				},
			},
		}, nil
	}

	if readParams.URI == "koda://workspace/audit" {
		events := s.store.ListAuditEvents(50)
		var sb strings.Builder
		for _, ev := range events {
			sb.WriteString(fmt.Sprintf("[%s] %s | %s: %s\n", ev.Timestamp.Format(time.RFC3339), ev.Actor, ev.Action, ev.Summary))
		}
		return map[string]any{
			"contents": []map[string]any{
				{
					"uri":      readParams.URI,
					"mimeType": "text/plain",
					"text":     sb.String(),
				},
			},
		}, nil
	}

	return nil, fmt.Errorf("resource URI %q not recognized", readParams.URI)
}

func (s *Server) resolveProjectID(args map[string]any) string {
	if args != nil {
		if id, ok := args["projectId"].(string); ok && id != "" {
			return id
		}
	}
	projects := s.store.ListProjects()
	if len(projects) > 0 {
		return projects[0].ID
	}
	return "default"
}

// ServeHTTP handles incoming HTTP JSON-RPC 2.0 requests over POST /api/v1/mcp.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Koda-Session-Token")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed: MCP expects POST for JSON-RPC 2.0", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if err != nil {
		http.Error(w, "Failed to read request body: "+err.Error(), http.StatusBadRequest)
		return
	}

	resp := s.HandleRequest(r.Context(), body)
	if resp == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_ = json.NewEncoder(w).Encode(resp)
}

// ServeStdio executes the MCP server over standard I/O (stdin/stdout), reading newline-delimited JSON-RPC messages.
// This allows desktop AI applications (Claude Desktop, Cursor, Gemini CLI) to launch Koda as an MCP subprocess:
// `koda.exe -mcp`
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		resp := s.HandleRequest(ctx, line)
		if resp != nil {
			respBytes, err := json.Marshal(resp)
			if err != nil {
				continue
			}
			_, _ = out.Write(append(respBytes, '\n'))
		}
	}

	return scanner.Err()
}
