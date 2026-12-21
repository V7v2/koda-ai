package agent

import (
	"errors"
	"testing"
)

func TestMathEvaluator_Evaluate(t *testing.T) {
	eval := NewMathEvaluator()

	tests := []struct {
		name       string
		expr       string
		wantVal    float64
		wantStr    string
		wantErr    bool
		errPattern error
	}{
		{
			name:    "Dad demo executive calculation",
			expr:    "(150000 - 12000) / 150000 * 100",
			wantVal: 92,
			wantStr: "92",
		},
		{
			name:    "Prefix calculate with currency commas",
			expr:    "Calculate ($150,000 - $12,000) / 150,000 * 100",
			wantVal: 92,
			wantStr: "92",
		},
		{
			name:    "Simple addition and multiplication",
			expr:    "10 + 5 * 2",
			wantVal: 20,
			wantStr: "20",
		},
		{
			name:    "Parentheses precedence",
			expr:    "(10 + 5) * 2",
			wantVal: 30,
			wantStr: "30",
		},
		{
			name:    "Floating point division",
			expr:    "1 / 4",
			wantVal: 0.25,
			wantStr: "0.25",
		},
		{
			name:    "Power operator",
			expr:    "2 ^ 3",
			wantVal: 8,
			wantStr: "8",
		},
		{
			name:    "Negative unary operator",
			expr:    "-5 + 10",
			wantVal: 5,
			wantStr: "5",
		},
		{
			name:       "Division by zero rejection",
			expr:       "100 / 0",
			wantErr:    true,
			errPattern: ErrDivisionByZero,
		},
		{
			name:       "Unbalanced parenthesis",
			expr:       "(100 + 20",
			wantErr:    true,
			errPattern: ErrInvalidMathSyntax,
		},
		{
			name:       "Invalid characters",
			expr:       "100 + rm -rf /",
			wantErr:    true,
			errPattern: ErrInvalidMathSyntax,
		},
		{
			name:       "Empty string",
			expr:       "   ",
			wantErr:    true,
			errPattern: ErrEmptyExpression,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			val, str, err := eval.Evaluate(tt.expr)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tt.errPattern != nil && !errors.Is(err, tt.errPattern) {
					t.Fatalf("expected error %v, got %v", tt.errPattern, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if val != tt.wantVal {
				t.Errorf("val = %v, want %v", val, tt.wantVal)
			}
			if str != tt.wantStr {
				t.Errorf("str = %q, want %q", str, tt.wantStr)
			}
		})
	}
}
