package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/domain"
)

type handlerRoundTripper struct {
	handler http.HandlerFunc
}

func (h handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.handler(rec, req)
	return rec.Result(), nil
}

func newMockHTTPClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{
		Transport: handlerRoundTripper{handler: handler},
	}
}

func TestProviderRefusesToFabricateWhenCredentialsMissing(t *testing.T) {
	reg := NewRegistry(config.Config{}, nil)

	cases := []struct {
		providerID string
		modelID    string
	}{
		{"openai", "gpt-4o"},
		{"anthropic", "claude-3-7-sonnet-latest"},
		{"gemini", "gemini-2.5-pro"},
	}

	for _, tc := range cases {
		ad, err := reg.GetAdapter(tc.providerID)
		if err != nil {
			t.Fatalf("get adapter %s: %v", tc.providerID, err)
		}
		if ad.Info().AuthConfigured {
			t.Fatalf("expected AuthConfigured=false for %s without key", tc.providerID)
		}
		var chunks []string
		_, err = ad.StreamCompletion(context.Background(), CompletionRequest{
			ProviderID: tc.providerID,
			ModelID:    tc.modelID,
			Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
		}, func(chunk string) error {
			chunks = append(chunks, chunk)
			return nil
		})
		if !errors.Is(err, ErrCredentialsMissing) {
			t.Fatalf("expected ErrCredentialsMissing for %s, got %v", tc.providerID, err)
		}
		if len(chunks) > 0 {
			t.Fatalf("adapter %s emitted chunks despite missing credentials: %v", tc.providerID, chunks)
		}
	}
}

func TestOpenAIAdapterLiveSSEStreaming(t *testing.T) {
	client := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-openai-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Koda "}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"OpenAI "}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"verified."}}]}`)
		fmt.Fprintln(w, `data: [DONE]`)
	})

	ad := NewOpenAIAdapter("test-openai-key", "https://api.openai.com/v1", client)
	var sb strings.Builder
	sim, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID:   "openai",
		ModelID:      "gpt-4o",
		SystemPrompt: "System prompt test",
		Messages:     []domain.Message{{Role: domain.RoleUser, Content: "Ping"}},
	}, func(chunk string) error {
		sb.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sim {
		t.Fatalf("expected simulated=false for live OpenAI adapter")
	}
	if sb.String() != "Koda OpenAI verified." {
		t.Fatalf("unexpected streamed output: %q", sb.String())
	}
}

func TestAnthropicAndGeminiLiveSSEStreaming(t *testing.T) {
	anthClient := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test-anth-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Claude stream OK"}}`)
	})

	anth := NewAnthropicAdapter("test-anth-key", "https://api.anthropic.com/v1", anthClient)
	var anthOut strings.Builder
	sim, err := anth.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "anthropic",
		ModelID:    "claude-3-7-sonnet-latest",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Ping"}},
	}, func(chunk string) error {
		anthOut.WriteString(chunk)
		return nil
	})
	if err != nil || sim || anthOut.String() != "Claude stream OK" {
		t.Fatalf("anthropic stream failed: sim=%v err=%v out=%q", sim, err, anthOut.String())
	}

	gemClient := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "test-gem-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Gemini stream OK"}]}}]}`)
	})

	gem := NewGeminiAdapter("test-gem-key", "https://generativelanguage.googleapis.com/v1beta", gemClient)
	var gemOut strings.Builder
	sim, err = gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-2.5-pro",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Ping"}},
	}, func(chunk string) error {
		gemOut.WriteString(chunk)
		return nil
	})
	if err != nil || sim || gemOut.String() != "Gemini stream OK" {
		t.Fatalf("gemini stream failed: sim=%v err=%v out=%q", sim, err, gemOut.String())
	}
}

func TestSandboxAdapterExplicitlyLabelsSimulation(t *testing.T) {
	sbAdapter := NewSandboxAdapter()
	sbAdapter.delay = 0

	proj := domain.Project{
		ID:   "proj_1",
		Name: "Test Project",
		ContextItems: []domain.ProjectContextItem{
			{ID: "c1", Title: "Pinned Spec", Kind: domain.ContextKindArchitecturePin, Content: "Spec body", Pinned: true, TokenEstimate: 3},
		},
	}
	sys, pinned, _ := AssembleProjectContext(proj)

	var out strings.Builder
	sim, err := sbAdapter.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID:    "koda-sandbox",
		ModelID:       "koda-diagnostic-v1",
		Project:       proj,
		SystemPrompt:  sys,
		PinnedContext: pinned,
		Messages:      []domain.Message{{Role: domain.RoleUser, Content: "Check context"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("sandbox error: %v", err)
	}
	if !sim {
		t.Fatalf("expected simulated=true for sandbox adapter")
	}
	if !strings.Contains(out.String(), "[SIMULATED — KODA LOCAL DIAGNOSTIC SANDBOX]") {
		t.Fatalf("expected explicit simulation banner in output: %s", out.String())
	}
	if !strings.Contains(out.String(), "Pinned Spec") {
		t.Fatalf("expected pinned context title in diagnostic output: %s", out.String())
	}
}

func TestSandboxRecognizesCommonDemonstrationPrompts(t *testing.T) {
	sbAdapter := NewSandboxAdapter()
	sbAdapter.delay = 0

	proj := domain.Project{
		ID:   "proj_test",
		Name: "Test Project",
	}

	tests := []struct {
		prompt      string
		expectMatch string
		avoidDump   string
	}{
		{
			prompt:      "Explain the solar system",
			expectMatch: "The Solar System",
			avoidDump:   "Turn Telemetry & Context Inspection",
		},
		{
			prompt:      "hello",
			expectMatch: "Hey! How can I help you today?",
			avoidDump:   "Turn Telemetry & Context Inspection",
		},
		{
			prompt:      "who are you",
			expectMatch: "Identity & Operating Mode",
			avoidDump:   "The Koda server assembled your project's system instructions",
		},
		{
			prompt:      "What is Koda?",
			expectMatch: "About Koda Genesis",
			avoidDump:   "Turn Telemetry & Context Inspection",
		},
		{
			prompt:      "What context is available?",
			expectMatch: "Project Context Overview",
			avoidDump:   "Turn Telemetry & Context Inspection",
		},
		{
			prompt:      "Calculate 500 divided by 20",
			expectMatch: "Supported Demonstration Prompts",
			avoidDump:   "Turn Telemetry & Context Inspection",
		},
	}

	for _, tc := range tests {
		t.Run(tc.prompt, func(t *testing.T) {
			var out strings.Builder
			sim, err := sbAdapter.StreamCompletion(context.Background(), CompletionRequest{
				ProviderID: "koda-sandbox",
				ModelID:    "koda-diagnostic-v1",
				Project:    proj,
				Messages:   []domain.Message{{Role: domain.RoleUser, Content: tc.prompt}},
			}, func(chunk string) error {
				out.WriteString(chunk)
				return nil
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !sim {
				t.Fatalf("expected simulated=true")
			}
			res := out.String()
			if tc.prompt != "hello" && !strings.Contains(res, "[SIMULATED — KODA LOCAL DIAGNOSTIC SANDBOX]") {
				t.Fatalf("missing simulated banner")
			}
			if tc.prompt == "hello" && strings.Contains(res, "[SIMULATED") {
				t.Fatalf("normal greeting should not contain simulation banner in conversational content: %s", res)
			}
			if !strings.Contains(res, tc.expectMatch) {
				t.Fatalf("expected output to contain %q, got: %s", tc.expectMatch, res)
			}
			if strings.Contains(res, tc.avoidDump) {
				t.Fatalf("output unexpectedly contained internal architecture dump %q: %s", tc.avoidDump, res)
			}
		})
	}
}

func TestSSEStreamingHandlesLargeLinesWithoutBufferOverflow(t *testing.T) {
	// Construct a JSON delta string exceeding bufio.MaxScanTokenSize (64KB), e.g. 100KB of content
	largeChunk := strings.Repeat("A", 100*1024)
	largeJSON := fmt.Sprintf(`data: {"choices":[{"delta":{"content":%q}}]}`+"\n\n", largeChunk)

	client := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, largeJSON)
		fmt.Fprintln(w, "data: [DONE]")
	})

	ad := NewOpenAIAdapter("test-key", "https://api.openai.com/v1", client)
	var sb strings.Builder
	_, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "openai",
		ModelID:    "gpt-4o",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Large payload check"}},
	}, func(chunk string) error {
		sb.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("large SSE line failed with error: %v", err)
	}
	if sb.Len() != len(largeChunk) {
		t.Fatalf("expected streamed length %d, got %d", len(largeChunk), sb.Len())
	}
}

func TestSSEStreamingContextCancellationStopsStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	calledChunks := 0
	client := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"first"}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"second"}}]}`)
	})

	ad := NewOpenAIAdapter("test-key", "https://api.openai.com/v1", client)
	_, err := ad.StreamCompletion(ctx, CompletionRequest{
		ProviderID: "openai",
		ModelID:    "gpt-4o",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "cancel test"}},
	}, func(chunk string) error {
		calledChunks++
		cancel() // Cancel context immediately after first chunk
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if calledChunks != 1 {
		t.Fatalf("expected stream to stop after 1 chunk, got %d", calledChunks)
	}
}

func TestDefaultStreamingHTTPClientConfiguration(t *testing.T) {
	cl := DefaultStreamingHTTPClient()
	if cl.Timeout != 0 {
		t.Fatalf("expected client Timeout=0 (no blanket stream cutoff), got %v", cl.Timeout)
	}
	transport, ok := cl.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", cl.Transport)
	}
	if transport.ResponseHeaderTimeout == 0 {
		t.Fatalf("expected non-zero ResponseHeaderTimeout")
	}
	if transport.TLSHandshakeTimeout == 0 {
		t.Fatalf("expected non-zero TLSHandshakeTimeout")
	}
}

func TestOpenAIInBandSSEErrorPropagation(t *testing.T) {
	// 1. In-band JSON error inside data field
	client1 := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Partial start... "}}]}`)
		fmt.Fprintln(w, `data: {"error":{"message":"Rate limit exceeded for model","type":"rate_limit_error","code":"rate_limit_exceeded"}}`)
	})

	ad1 := NewOpenAIAdapter("test-key", "https://api.openai.com/v1", client1)
	var out1 strings.Builder
	_, err1 := ad1.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "openai",
		ModelID:    "gpt-4o",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
	}, func(chunk string) error {
		out1.WriteString(chunk)
		return nil
	})
	if err1 == nil {
		t.Fatalf("expected error from in-band error payload, got nil")
	}
	if !strings.Contains(err1.Error(), "rate_limit_error") || !strings.Contains(err1.Error(), "Rate limit exceeded") {
		t.Fatalf("unexpected error message: %v", err1)
	}
	if out1.String() != "Partial start... " {
		t.Fatalf("expected partial delta received before error, got %q", out1.String())
	}

	// 2. Error delivered via event: error line
	client2 := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, "event: error")
		fmt.Fprintln(w, `data: {"message":"Upstream OpenAI gateway timeout"}`)
	})

	ad2 := NewOpenAIAdapter("test-key", "https://api.openai.com/v1", client2)
	_, err2 := ad2.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "openai",
		ModelID:    "gpt-4o",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
	}, func(chunk string) error {
		return nil
	})
	if err2 == nil {
		t.Fatalf("expected error for event: error, got nil")
	}
	if !strings.Contains(err2.Error(), "Upstream OpenAI gateway timeout") {
		t.Fatalf("unexpected error content: %v", err2)
	}
}

func TestAnthropicInBandSSEErrorPropagation(t *testing.T) {
	client := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `event: content_block_delta`)
		fmt.Fprintln(w, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"First Claude delta "}}`)
		fmt.Fprintln(w, `event: error`)
		fmt.Fprintln(w, `data: {"type":"error","error":{"type":"overloaded_error","message":"Anthropic servers overloaded"}}`)
	})

	ad := NewAnthropicAdapter("test-key", "https://api.anthropic.com/v1", client)
	var out strings.Builder
	_, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "anthropic",
		ModelID:    "claude-3-7-sonnet-latest",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err == nil {
		t.Fatalf("expected error for Anthropic overloaded_error, got nil")
	}
	if !strings.Contains(err.Error(), "overloaded_error") || !strings.Contains(err.Error(), "Anthropic servers overloaded") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if out.String() != "First Claude delta " {
		t.Fatalf("expected delta before error, got %q", out.String())
	}
}

func TestGeminiInBandSSEErrorPropagation(t *testing.T) {
	client := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Gemini part 1 "}]}}]}`)
		fmt.Fprintln(w, `data: {"error":{"code":429,"message":"Resource has been exhausted","status":"RESOURCE_EXHAUSTED"}}`)
	})

	ad := NewGeminiAdapter("test-key", "https://generativelanguage.googleapis.com/v1beta", client)
	var out strings.Builder
	_, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-2.5-pro",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err == nil {
		t.Fatalf("expected error for Gemini in-band error, got nil")
	}
	if !strings.Contains(err.Error(), "RESOURCE_EXHAUSTED") || !strings.Contains(err.Error(), "Resource has been exhausted") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if out.String() != "Gemini part 1 " {
		t.Fatalf("expected delta before error, got %q", out.String())
	}
}

func TestSSEStreamingMalformedEventsAndCommentsPreserved(t *testing.T) {
	client := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `: ping keepalive comment`)
		fmt.Fprintln(w, `data: {invalid json snippet}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Valid after malformed."}}]}`)
		fmt.Fprintln(w, `data: [DONE]`)
	})

	ad := NewOpenAIAdapter("test-key", "https://api.openai.com/v1", client)
	var out strings.Builder
	_, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "openai",
		ModelID:    "gpt-4o",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Test"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("expected successful stream recovery across malformed line, got: %v", err)
	}
	if out.String() != "Valid after malformed." {
		t.Fatalf("expected valid content, got %q", out.String())
	}
}

func TestGeminiMissingCredentials(t *testing.T) {
	gem := NewGeminiAdapter("", "", nil)
	info := gem.Info()
	if info.AuthConfigured {
		t.Fatalf("expected AuthConfigured=false when key is empty")
	}
	if info.VerificationStatus != domain.VerificationMissingCredentials {
		t.Fatalf("expected VerificationMissingCredentials, got %q", info.VerificationStatus)
	}

	var chunks []string
	_, err := gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-2.0-flash",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
	}, func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	})

	if !errors.Is(err, ErrCredentialsMissing) {
		t.Fatalf("expected ErrCredentialsMissing, got %v", err)
	}
	if len(chunks) > 0 {
		t.Fatalf("expected zero chunks, got %v", chunks)
	}
}

func TestGeminiInvalidCredentialsHTTP400(t *testing.T) {
	mockClient := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintln(w, `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`)
	})

	gem := NewGeminiAdapter("invalid-api-key", "https://generativelanguage.googleapis.com/v1beta", mockClient)
	infoBefore := gem.Info()
	if infoBefore.VerificationStatus != domain.VerificationConfiguredReady {
		t.Fatalf("expected VerificationConfiguredReady before call, got %q", infoBefore.VerificationStatus)
	}

	var chunks []string
	_, err := gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-2.0-flash",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Ping"}},
	}, func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	})

	if err == nil {
		t.Fatalf("expected error on HTTP 400 invalid credentials, got nil")
	}
	if !strings.Contains(err.Error(), "INVALID_ARGUMENT") || !strings.Contains(err.Error(), "API key not valid") {
		t.Fatalf("expected INVALID_ARGUMENT and key not valid in error, got: %v", err)
	}

	infoAfter := gem.Info()
	if infoAfter.VerificationStatus != domain.VerificationRequestFailed {
		t.Fatalf("expected VerificationRequestFailed after error, got %q", infoAfter.VerificationStatus)
	}
}

func TestGeminiSuccessfulMultiChunkSSEStream(t *testing.T) {
	mockClient := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "valid-gemini-test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/models/gemini-2.0-flash:streamGenerateContent") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Koda "}]}}]}`)
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Gemini 2.0 Flash "}]}}]}`)
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"streaming verified."}]}}]}`)
	})

	gem := NewGeminiAdapter("valid-gemini-test-key", "https://generativelanguage.googleapis.com/v1beta", mockClient)
	var sb strings.Builder
	sim, err := gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID:   "gemini",
		ModelID:      "gemini-2.0-flash",
		SystemPrompt: "You are Koda.",
		Messages:     []domain.Message{{Role: domain.RoleUser, Content: "Verify streaming"}},
	}, func(chunk string) error {
		sb.WriteString(chunk)
		return nil
	})

	if err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}
	if sim {
		t.Fatalf("expected simulated=false for genuine Gemini adapter")
	}
	expected := "Koda Gemini 2.0 Flash streaming verified."
	if sb.String() != expected {
		t.Fatalf("expected %q, got %q", expected, sb.String())
	}

	info := gem.Info()
	if info.VerificationStatus != domain.VerificationConnectionVerified {
		t.Fatalf("expected VerificationConnectionVerified after success, got %q", info.VerificationStatus)
	}
}

func TestGeminiRateLimitingHTTP429(t *testing.T) {
	mockClient := newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprintln(w, `{"error":{"code":429,"message":"Resource has been exhausted (e.g. check quota).","status":"RESOURCE_EXHAUSTED"}}`)
	})

	gem := NewGeminiAdapter("quota-key", "https://generativelanguage.googleapis.com/v1beta", mockClient)
	_, err := gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-1.5-flash",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Quota test"}},
	}, func(chunk string) error {
		return nil
	})

	if err == nil {
		t.Fatalf("expected 429 error, got nil")
	}
	if !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "RESOURCE_EXHAUSTED") {
		t.Fatalf("expected 429 and RESOURCE_EXHAUSTED in error, got: %v", err)
	}
	if gem.Info().VerificationStatus != domain.VerificationRequestFailed {
		t.Fatalf("expected VerificationRequestFailed on 429")
	}
}

func TestGeminiMetadataAndCapabilities(t *testing.T) {
	gem := NewGeminiAdapter("test-key", "", nil)
	info := gem.Info()

	if len(info.Models) < 3 {
		t.Fatalf("expected at least 3 models, got %d", len(info.Models))
	}

	// Verify required official models
	requiredModels := []string{"gemini-2.0-flash", "gemini-1.5-flash", "gemini-1.5-pro"}
	for _, id := range requiredModels {
		spec, ok := gem.SupportsModel(id)
		if !ok {
			t.Fatalf("expected model %s to be supported", id)
		}
		if !spec.Capabilities.Streaming {
			t.Fatalf("model %s must support streaming", id)
		}
		if !spec.Capabilities.SystemPrompt {
			t.Fatalf("model %s must support system prompt", id)
		}
		if spec.Capabilities.MaxContextTokens < 1000000 {
			t.Fatalf("model %s expected >= 1M context, got %d", id, spec.Capabilities.MaxContextTokens)
		}
	}

	// Unsupported model returns ErrModelNotFound
	_, ok := gem.SupportsModel("gemini-unsupported-model-v99")
	if ok {
		t.Fatalf("expected unsupported model to return false")
	}
	_, err := gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-unsupported-model-v99",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Test"}},
	}, nil)
	if !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("expected ErrModelNotFound, got %v", err)
	}
}

func TestGeminiNilClientStreamDoesNotPanic(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"safe default client"}]}}]}`)
	}))
	defer ts.Close()

	gem := NewGeminiAdapter("test-key", ts.URL, nil)
	var sb strings.Builder
	_, err := gem.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "gemini-2.0-flash",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Test"}},
	}, func(chunk string) error {
		sb.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("unexpected error with nil client: %v", err)
	}
	if sb.String() != "safe default client" {
		t.Fatalf("expected 'safe default client', got %q", sb.String())
	}
}

func TestGrokAndPerplexityValidateKey(t *testing.T) {
	// Grok validation with mock server
	tsGrok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer valid-grok-key" {
			w.WriteHeader(http.StatusOK)
			fmt.Fprintln(w, `{"data":[{"id":"grok-3"}]}`)
		} else {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintln(w, `{"error":"Unauthorized"}`)
		}
	}))
	defer tsGrok.Close()

	grokAd := NewGrokAdapter("valid-grok-key", tsGrok.URL, tsGrok.Client())
	if err := grokAd.ValidateKey(context.Background(), ""); err != nil {
		t.Fatalf("expected valid grok key to pass, got: %v", err)
	}

	if err := grokAd.ValidateKey(context.Background(), "invalid-key"); err == nil {
		t.Fatalf("expected invalid grok key to fail")
	}

	// Perplexity key validation
	pplxAd := NewPerplexityAdapter("", "", nil)
	if err := pplxAd.ValidateKey(context.Background(), ""); err == nil {
		t.Fatalf("expected empty perplexity key to fail")
	}
	if err := pplxAd.ValidateKey(context.Background(), "sk-invalid-prefix"); err == nil {
		t.Fatalf("expected perplexity key without pplx- prefix to fail")
	}
	if err := pplxAd.ValidateKey(context.Background(), "pplx-valid-secret-key-12345"); err != nil {
		t.Fatalf("expected valid pplx- key to pass, got: %v", err)
	}
}

func TestMistralAdapter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			if r.Header.Get("Authorization") == "Bearer valid-mistral-key" {
				w.WriteHeader(http.StatusOK)
				fmt.Fprintln(w, `{"data":[{"id":"mistral-large-latest"}]}`)
			} else {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprintln(w, `{"message":"Unauthorized"}`)
			}
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			if r.Header.Get("Authorization") != "Bearer valid-mistral-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"Hello from Mistral"}}]}`)
			flusher.Flush()
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	ad := NewMistralAdapter("valid-mistral-key", ts.URL+"/v1", ts.Client())
	if _, ok := ad.SupportsModel("mistral-large-latest"); !ok {
		t.Fatal("expected mistral-large-latest to be supported")
	}
	if _, ok := ad.SupportsModel("codestral-latest"); !ok {
		t.Fatal("expected codestral-latest to be supported")
	}

	// ValidateKey
	if err := ad.ValidateKey(context.Background(), ""); err != nil {
		t.Fatalf("expected valid key to validate, got %v", err)
	}
	if err := ad.ValidateKey(context.Background(), "bad-key"); err == nil {
		t.Fatal("expected bad key to fail")
	}

	// Streaming completion
	var out strings.Builder
	sim, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "mistral",
		ModelID:    "mistral-large-latest",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hi"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("streaming failed: %v", err)
	}
	if sim {
		t.Fatal("expected simulated=false for live adapter")
	}
	if out.String() != "Hello from Mistral" {
		t.Fatalf("expected 'Hello from Mistral', got %q", out.String())
	}
}

func TestMetaAdapter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth != "Bearer valid-groq-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid API Key"}}`))
			return
		}
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"llama-3.3-70b-versatile"},{"id":"llama-3.1-8b-instant"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hello from Meta Llama\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	ad := NewMetaAdapter("valid-groq-key", ts.URL+"/v1", ts.Client())
	if _, ok := ad.SupportsModel("llama-3.3-70b-versatile"); !ok {
		t.Fatal("expected llama-3.3-70b-versatile to be supported")
	}
	if _, ok := ad.SupportsModel("llama-3.1-8b-instant"); !ok {
		t.Fatal("expected llama-3.1-8b-instant to be supported")
	}

	// ValidateKey
	if err := ad.ValidateKey(context.Background(), ""); err != nil {
		t.Fatalf("expected valid key to validate, got %v", err)
	}
	if err := ad.ValidateKey(context.Background(), "bad-key"); err == nil {
		t.Fatal("expected bad key to fail")
	}

	// Streaming completion
	var out strings.Builder
	sim, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "meta",
		ModelID:    "llama-3.3-70b-versatile",
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hi"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("streaming failed: %v", err)
	}
	if sim {
		t.Fatal("expected simulated=false for live adapter")
	}
	if out.String() != "Hello from Meta Llama" {
		t.Fatalf("expected 'Hello from Meta Llama', got %q", out.String())
	}
}

func TestGeminiDynamicModelDiscoveryAndValidation(t *testing.T) {
	mux := http.NewServeMux()

	// 1. Dynamic Models Catalog
	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-goog-api-key")
		if key != "valid-gemini-key" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintln(w, `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintln(w, `{
			"models": [
				{
					"name": "models/gemini-2.5-pro",
					"displayName": "Gemini 2.5 Pro",
					"description": "Deep reasoning model",
					"inputTokenLimit": 2097152,
					"outputTokenLimit": 65536,
					"supportedGenerationMethods": ["generateContent", "streamGenerateContent"]
				},
				{
					"name": "models/gemini-next-gen-v3",
					"displayName": "Gemini Next Gen V3",
					"description": "Experimental future workhorse",
					"inputTokenLimit": 1048576,
					"outputTokenLimit": 8192,
					"supportedGenerationMethods": ["generateContent", "streamGenerateContent"]
				},
				{
					"name": "models/text-embedding-004",
					"displayName": "Text Embedding 004",
					"supportedGenerationMethods": ["embedContent"]
				}
			]
		}`)
	})

	// 2. Stream generation
	mux.HandleFunc("/models/gemini-2.5-pro:streamGenerateContent", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"candidates":[{"content":{"parts":[{"text":"Streamed via discovered model"}]}}]}`)
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	ad := NewGeminiAdapter("valid-gemini-key", ts.URL, ts.Client())

	// ValidateKey discovers models
	if err := ad.ValidateKey(context.Background(), ""); err != nil {
		t.Fatalf("expected valid key to validate, got %v", err)
	}

	// Verify embedding-only model was filtered out and generative models were discovered
	if _, ok := ad.SupportsModel("text-embedding-004"); ok {
		t.Fatal("expected non-generative embedding model to be filtered out")
	}
	spec, ok := ad.SupportsModel("gemini-next-gen-v3")
	if !ok {
		t.Fatal("expected dynamically discovered gemini-next-gen-v3 to be supported")
	}
	if spec.DisplayName != "Gemini Next Gen V3" {
		t.Fatalf("expected display name 'Gemini Next Gen V3', got %q", spec.DisplayName)
	}

	// Test StreamCompletion with default empty ModelID (picks first available discovered model)
	var out strings.Builder
	sim, err := ad.StreamCompletion(context.Background(), CompletionRequest{
		ProviderID: "gemini",
		ModelID:    "", // omitted ModelID; should use established first discovered model
		Messages:   []domain.Message{{Role: domain.RoleUser, Content: "Hello"}},
	}, func(chunk string) error {
		out.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("stream completion failed: %v", err)
	}
	if sim {
		t.Fatal("expected live adapter to return simulated=false")
	}
	if out.String() != "Streamed via discovered model" {
		t.Fatalf("expected 'Streamed via discovered model', got %q", out.String())
	}

	// ValidateKey with bad key returns structured upstream error
	if err := ad.ValidateKey(context.Background(), "bad-key"); err == nil {
		t.Fatal("expected bad key to fail validation")
	} else if !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
		t.Fatalf("expected INVALID_ARGUMENT in error, got: %v", err)
	}
}

func TestGeminiValidationFallbackSingleModel(t *testing.T) {
	mux := http.NewServeMux()

	// /models catalog endpoint returns 404 (simulating single model test stub or proxy)
	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})

	// Single model metadata endpoint
	mux.HandleFunc("/models/gemini-2.0-flash", func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-goog-api-key")
		if key != "valid-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"name":"models/gemini-2.0-flash","displayName":"Gemini 2.0 Flash"}`)
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	ad := NewGeminiAdapter("valid-key", ts.URL, ts.Client())
	if err := ad.ValidateKey(context.Background(), ""); err != nil {
		t.Fatalf("expected fallback to /models/gemini-2.0-flash to succeed, got %v", err)
	}
}
