package provider

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "net/http"
    

    "kodadev.in/koda/internal/domain"
)

// OllamaAdapter implements ProviderAdapter for a local Ollama server.
// It discovers models via the Ollama CLI HTTP API and streams completions
// using the /api/generate endpoint.
type OllamaAdapter struct {
    endpoint string       // base URL, e.g. http://127.0.0.1:11434
    models   []domain.ModelSpec
    client   *http.Client
}

// NewOllamaAdapter creates an adapter that talks to the default local
// Ollama instance. It queries the running Ollama service to populate the
// model list. If the service is unreachable, the adapter will still be
// created but its model slice will be empty – callers must handle the
// error when attempting to use a model.
func NewOllamaAdapter() *OllamaAdapter {
    a := &OllamaAdapter{
        endpoint: "http://127.0.0.1:11434",
        client:   &http.Client{Timeout: 0}, // streaming requests manage their own timeouts via context
    }
    // Populate models lazily; ignore errors here – they will surface on use.
    _ = a.refreshModels()
    return a
}

// refreshModels queries Ollama for the list of available models and stores
// them as domain.ModelSpec values. It returns an error only if the request
// fails; callers can decide whether to treat an empty list as a fatal
// condition.
func (a *OllamaAdapter) refreshModels() error {
    type listResp struct {
        Models []struct {
            Name string `json:"name"`
            // Ollama does not expose size/quantization directly via list; we set
            // placeholder values.
            // Size will be unknown; clients should treat zero as "unknown".
        } `json:"models"`
    }
    resp, err := a.client.Get(fmt.Sprintf("%s/api/tags", a.endpoint))
    if err != nil {
        return fmt.Errorf("ollama list request failed: %w", err)
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        return fmt.Errorf("ollama list returned status %d", resp.StatusCode)
    }
    var lr listResp
    if err := json.NewDecoder(resp.Body).Decode(&lr); err != nil {
        return fmt.Errorf("decode ollama list response: %w", err)
    }
    specs := make([]domain.ModelSpec, 0, len(lr.Models))
    for _, m := range lr.Models {
        specs = append(specs, domain.ModelSpec{ID: m.Name, ProviderID: "ollama", DisplayName: m.Name})
    }
    a.models = specs
    return nil
}

// Info returns static provider information for the local Ollama instance.
func (a *OllamaAdapter) Info() domain.ProviderInfo {
    return domain.ProviderInfo{
        ID:                 "ollama",
        Name:               "Local Ollama",
        Badge:              "LOCAL",
        Description:        "Local Ollama server providing OpenAI‑compatible REST endpoints.",
        EnvKeyName:         "(none – runs locally)",
        EndpointHost:       a.endpoint,
        AuthConfigured:     len(a.models) > 0, // only considered configured if models are present / server reached
        ImplementationMode: domain.ModeLiveHTTP,
        VerificationStatus: domain.VerificationConfiguredReady,
        StatusNote:         "Ollama must be running on the host. No external network calls.",
        Models:             a.models,
    }
}

// SupportsModel reports whether the requested model ID exists in the
// populated model list.
func (a *OllamaAdapter) SupportsModel(modelID string) (domain.ModelSpec, bool) {
    for _, m := range a.models {
        if m.ID == modelID {
            return m, true
        }
    }
    // Attempt a lazy refresh in case a model was just downloaded.
    if err := a.refreshModels(); err == nil {
        for _, m := range a.models {
            if m.ID == modelID {
                return m, true
            }
        }
    }
    return domain.ModelSpec{}, false
}

// StreamCompletion forwards the request to Ollama's /api/generate endpoint.
// The Ollama API expects a JSON payload with model, prompt, stream=true, and
// optional system/message fields. For simplicity we concatenate systemPrompt and
// messages into a single prompt. The function streams each "response" chunk via
// the onDelta callback.
func (a *OllamaAdapter) StreamCompletion(ctx context.Context, req CompletionRequest, onDelta func(chunk string) error) (bool, error) {
    // Verify the model is available.
    if _, ok := a.SupportsModel(req.ModelID); !ok {
        return true, fmt.Errorf("%w: %s", ErrModelNotFound, req.ModelID)
    }

    // Build the prompt. Ollama supports a single "prompt" string. We'll combine
    // system prompt and the last user message (if any) to emulate a chat turn.
    var prompt string
    if req.SystemPrompt != "" {
        prompt = req.SystemPrompt + "\n"
    }
    if len(req.Messages) > 0 {
        // Use the most recent user message as the active prompt.
        last := req.Messages[len(req.Messages)-1]
        prompt += last.Content
    }

    payload := map[string]any{
        "model":  req.ModelID,
        "prompt": prompt,
        "stream": true,
    }
    // Optional context items are ignored for now; they could be injected as
    // system messages in a future iteration.
    body, err := json.Marshal(payload)
    if err != nil {
        return true, fmt.Errorf("marshal ollama payload: %w", err)
    }

    httpReq, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/api/generate", a.endpoint), bytes.NewReader(body))
    if err != nil {
        return true, fmt.Errorf("create ollama request: %w", err)
    }
    httpReq.Header.Set("Content-Type", "application/json")

    resp, err := a.client.Do(httpReq)
    if err != nil {
        return true, fmt.Errorf("ollama request error: %w", err)
    }
    defer resp.Body.Close()
    if resp.StatusCode != http.StatusOK {
        // Read body for debugging.
        b, _ := io.ReadAll(resp.Body)
        return true, fmt.Errorf("ollama returned %d: %s", resp.StatusCode, string(b))
    }

    dec := json.NewDecoder(resp.Body)
    // The streaming format is newline‑delimited JSON objects with a "response"
    // field. We'll read each object and forward the response string.
    for {
        var chunk struct {
            Response string `json:"response"`
            Done     bool   `json:"done"`
        }
        if err := dec.Decode(&chunk); err != nil {
            if errors.Is(err, io.EOF) {
                break
            }
            return true, fmt.Errorf("decode ollama stream: %w", err)
        }
        if chunk.Response != "" {
            if err := onDelta(chunk.Response); err != nil {
                return true, err
            }
        }
        if chunk.Done {
            break
        }
    }
    return false, nil // Ollama is not a simulated provider; return simulated=false
}

// WithAPIKey exists to satisfy the ProviderAdapter interface but Ollama does
// not use API keys. It simply returns the same adapter.
func (a *OllamaAdapter) WithAPIKey(_ string) ProviderAdapter { return a }
