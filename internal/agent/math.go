package agent

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	ErrDivisionByZero    = errors.New("division by zero is undefined")
	ErrInvalidMathSyntax = errors.New("invalid mathematical expression syntax")
	ErrEmptyExpression   = errors.New("expression is empty")
)

// MathEvaluator provides a safe, deterministic arithmetic evaluator without external dependencies.
type MathEvaluator struct{}

func NewMathEvaluator() *MathEvaluator {
	return &MathEvaluator{}
}

type tokenType int

const (
	tokNumber tokenType = iota
	tokPlus
	tokMinus
	tokMul
	tokDiv
	tokPow
	tokLParen
	tokRParen
	tokEOF
)

type token struct {
	typ tokenType
	val float64
}

type mathParser struct {
	tokens []token
	pos    int
}

func (p *mathParser) peek() token {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}
	return token{typ: tokEOF}
}

func (p *mathParser) next() token {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

// parseExpression = parseTerm { ("+" | "-") parseTerm }
func (p *mathParser) parseExpression() (float64, error) {
	val, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for {
		tok := p.peek()
		if tok.typ == tokPlus {
			p.next()
			rhs, err := p.parseTerm()
			if err != nil {
				return 0, err
			}
			val += rhs
		} else if tok.typ == tokMinus {
			p.next()
			rhs, err := p.parseTerm()
			if err != nil {
				return 0, err
			}
			val -= rhs
		} else {
			break
		}
	}
	return val, nil
}

// parseTerm = parseFactor { ("*" | "/") parseFactor }
func (p *mathParser) parseTerm() (float64, error) {
	val, err := p.parseFactor()
	if err != nil {
		return 0, err
	}
	for {
		tok := p.peek()
		if tok.typ == tokMul {
			p.next()
			rhs, err := p.parseFactor()
			if err != nil {
				return 0, err
			}
			val *= rhs
		} else if tok.typ == tokDiv {
			p.next()
			rhs, err := p.parseFactor()
			if err != nil {
				return 0, err
			}
			if math.Abs(rhs) < 1e-12 {
				return 0, ErrDivisionByZero
			}
			val /= rhs
		} else {
			break
		}
	}
	return val, nil
}

// parseFactor = parseUnary [ "^" parseFactor ]
func (p *mathParser) parseFactor() (float64, error) {
	val, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	if p.peek().typ == tokPow {
		p.next()
		rhs, err := p.parseFactor()
		if err != nil {
			return 0, err
		}
		val = math.Pow(val, rhs)
	}
	return val, nil
}

// parseUnary = [ "+" | "-" ] parsePrimary
func (p *mathParser) parseUnary() (float64, error) {
	tok := p.peek()
	if tok.typ == tokPlus {
		p.next()
		return p.parsePrimary()
	}
	if tok.typ == tokMinus {
		p.next()
		val, err := p.parsePrimary()
		if err != nil {
			return 0, err
		}
		return -val, nil
	}
	return p.parsePrimary()
}

// parsePrimary = Number | "(" parseExpression ")"
func (p *mathParser) parsePrimary() (float64, error) {
	tok := p.peek()
	if tok.typ == tokNumber {
		p.next()
		return tok.val, nil
	}
	if tok.typ == tokLParen {
		p.next()
		val, err := p.parseExpression()
		if err != nil {
			return 0, err
		}
		if p.peek().typ != tokRParen {
			return 0, fmt.Errorf("%w: missing closing parenthesis", ErrInvalidMathSyntax)
		}
		p.next()
		return val, nil
	}
	return 0, fmt.Errorf("%w: unexpected token near position %d", ErrInvalidMathSyntax, p.pos)
}

func tokenize(input string) ([]token, error) {
	var tokens []token
	runes := []rune(input)
	n := len(runes)
	i := 0

	for i < n {
		r := runes[i]
		if unicode.IsSpace(r) {
			i++
			continue
		}
		switch r {
		case '+':
			tokens = append(tokens, token{typ: tokPlus})
			i++
		case '-':
			tokens = append(tokens, token{typ: tokMinus})
			i++
		case '*', 'x', 'X':
			tokens = append(tokens, token{typ: tokMul})
			i++
		case '/':
			tokens = append(tokens, token{typ: tokDiv})
			i++
		case '^':
			tokens = append(tokens, token{typ: tokPow})
			i++
		case '(':
			tokens = append(tokens, token{typ: tokLParen})
			i++
		case ')':
			tokens = append(tokens, token{typ: tokRParen})
			i++
		default:
			if unicode.IsDigit(r) || r == '.' {
				start := i
				hasDot := (r == '.')
				i++
				for i < n && (unicode.IsDigit(runes[i]) || runes[i] == '.') {
					if runes[i] == '.' {
						if hasDot {
							return nil, fmt.Errorf("%w: multiple decimal points in number", ErrInvalidMathSyntax)
						}
						hasDot = true
					}
					i++
				}
				numStr := string(runes[start:i])
				val, err := strconv.ParseFloat(numStr, 64)
				if err != nil {
					return nil, fmt.Errorf("%w: cannot parse number %q", ErrInvalidMathSyntax, numStr)
				}
				tokens = append(tokens, token{typ: tokNumber, val: val})
			} else {
				return nil, fmt.Errorf("%w: unsupported character %q", ErrInvalidMathSyntax, string(r))
			}
		}
	}
	tokens = append(tokens, token{typ: tokEOF})
	return tokens, nil
}

var cleanPrefixRe = regexp.MustCompile(`(?i)^(?:calculate|compute|solve|what\s+is|evaluate)\s+`)

// CleanExpression strips leading query verbs and normalizes common symbols.
func CleanExpression(expr string) string {
	clean := strings.TrimSpace(expr)
	clean = cleanPrefixRe.ReplaceAllString(clean, "")
	clean = strings.TrimRight(clean, "?.! ")
	// Clean currency symbols or commas in numbers like 150,000 -> 150000
	reCommas := regexp.MustCompile(`(\d+),(\d+)`)
	for reCommas.MatchString(clean) {
		clean = reCommas.ReplaceAllString(clean, "$1$2")
	}
	clean = strings.ReplaceAll(clean, "$", "")
	return strings.TrimSpace(clean)
}

// FormatResult converts a float64 to a clean string representation.
func FormatResult(val float64) string {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return fmt.Sprintf("%v", val)
	}
	if math.Abs(val-math.Round(val)) < 1e-9 {
		return fmt.Sprintf("%.0f", math.Round(val))
	}
	// Round to 6 decimal places, remove trailing zeros
	s := fmt.Sprintf("%.6f", val)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}

// Evaluate takes a mathematical expression string and calculates the deterministic result.
func (m *MathEvaluator) Evaluate(raw string) (float64, string, error) {
	clean := CleanExpression(raw)
	if clean == "" {
		return 0, "", ErrEmptyExpression
	}

	tokens, err := tokenize(clean)
	if err != nil {
		return 0, "", err
	}

	parser := &mathParser{tokens: tokens, pos: 0}
	val, err := parser.parseExpression()
	if err != nil {
		return 0, "", err
	}

	if parser.peek().typ != tokEOF {
		return 0, "", fmt.Errorf("%w: extra unexpected tokens at end", ErrInvalidMathSyntax)
	}

	return val, FormatResult(val), nil
}
