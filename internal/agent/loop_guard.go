package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrToolLoopDetected   = errors.New("agent loop guard blocked repeated identical tool invocation")
	ErrToolBudgetExceeded = errors.New("agent loop guard blocked tool invocation exceeding per-scope budget")
	ErrToolPingPongLoop   = errors.New("agent loop guard blocked oscillating ping-pong tool cycle")
)

// LoopGuardConfig defines deterministic safety bounds for agent tool calls within a scope.
type LoopGuardConfig struct {
	MaxIdenticalCalls int
	MaxToolBudget     int
}

// DefaultLoopGuardConfig returns standard safety limits for bounded tool execution.
func DefaultLoopGuardConfig() LoopGuardConfig {
	return LoopGuardConfig{
		MaxIdenticalCalls: 3,
		MaxToolBudget:     12,
	}
}

type scopeHistory struct {
	actionCounts map[string]int
	toolCounts   map[string]int
	sequence     []string
}

// LoopGuard tracks tool call fingerprints per project/conversation scope to prevent
// runaway identical invocations, budget exhaustion, and period-2/period-3 ping-pong loops.
type LoopGuard struct {
	mu     sync.Mutex
	cfg    LoopGuardConfig
	scopes map[string]*scopeHistory
}

// NewLoopGuard constructs a LoopGuard with the provided configuration.
func NewLoopGuard(cfg LoopGuardConfig) *LoopGuard {
	if cfg.MaxIdenticalCalls <= 0 {
		cfg.MaxIdenticalCalls = 3
	}
	if cfg.MaxToolBudget <= 0 {
		cfg.MaxToolBudget = 12
	}
	return &LoopGuard{
		cfg:    cfg,
		scopes: make(map[string]*scopeHistory),
	}
}

// CanonicalActionHash computes a deterministic SHA-256 digest of a tool ID and its arguments.
func CanonicalActionHash(toolID string, args map[string]string) string {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString(strings.TrimSpace(toolID))
	b.WriteByte('|')
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(strings.TrimSpace(args[k]))
		b.WriteByte(';')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// CheckAndRecord evaluates whether the candidate tool invocation should be allowed in scopeKey.
// If allowed, it records the invocation and returns nil; if blocked, it returns a descriptive error.
func (lg *LoopGuard) CheckAndRecord(scopeKey, toolID string, args map[string]string) error {
	lg.mu.Lock()
	defer lg.mu.Unlock()

	if scopeKey == "" {
		scopeKey = "global"
	}
	hist, ok := lg.scopes[scopeKey]
	if !ok {
		hist = &scopeHistory{
			actionCounts: make(map[string]int),
			toolCounts:   make(map[string]int),
		}
		lg.scopes[scopeKey] = hist
	}

	actionHash := CanonicalActionHash(toolID, args)
	nextIdentical := hist.actionCounts[actionHash] + 1
	if nextIdentical >= lg.cfg.MaxIdenticalCalls {
		return fmt.Errorf("%w: tool %q called %d times with identical arguments (hash %s)",
			ErrToolLoopDetected, toolID, nextIdentical, actionHash[:12])
	}

	nextToolCount := hist.toolCounts[toolID] + 1
	if nextToolCount > lg.cfg.MaxToolBudget {
		return fmt.Errorf("%w: tool %q reached %d/%d allowed calls in scope",
			ErrToolBudgetExceeded, toolID, nextToolCount, lg.cfg.MaxToolBudget)
	}

	candidateSeq := append(append([]string(nil), hist.sequence...), actionHash)
	if isPingPongCycle(candidateSeq) {
		return fmt.Errorf("%w: tool %q triggered an alternating call cycle", ErrToolPingPongLoop, toolID)
	}

	hist.actionCounts[actionHash] = nextIdentical
	hist.toolCounts[toolID] = nextToolCount
	hist.sequence = candidateSeq
	if len(hist.sequence) > 24 {
		hist.sequence = hist.sequence[len(hist.sequence)-24:]
	}
	return nil
}

// ResetAll clears all recorded tool invocation history across scopes.
func (lg *LoopGuard) ResetAll() {
	lg.mu.Lock()
	defer lg.mu.Unlock()
	lg.scopes = make(map[string]*scopeHistory)
}

func isPingPongCycle(seq []string) bool {
	n := len(seq)
	// Period-2 oscillation: A-B-A-B where A != B
	if n >= 4 {
		a1, b1, a2, b2 := seq[n-4], seq[n-3], seq[n-2], seq[n-1]
		if a1 != b1 && a1 == a2 && b1 == b2 {
			return true
		}
	}
	// Period-3 oscillation: A-B-C-A-B-C where at least two elements differ
	if n >= 6 {
		a1, b1, c1 := seq[n-6], seq[n-5], seq[n-4]
		a2, b2, c2 := seq[n-3], seq[n-2], seq[n-1]
		if (a1 != b1 || b1 != c1) && a1 == a2 && b1 == b2 && c1 == c2 {
			return true
		}
	}
	return false
}
