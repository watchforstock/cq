package cq

import (
	"fmt"
	"strings"
	"unicode"
)

// EvaluateSecurity implements Accumulo-style visibility expressions.
func EvaluateSecurity(expression string, authorizations []string) bool {
	if strings.TrimSpace(expression) == "" {
		return true
	}
	auth := make(map[string]bool, len(authorizations))
	for _, authorization := range authorizations {
		auth[strings.TrimSpace(authorization)] = true
	}
	p := &securityParser{expr: strings.TrimSpace(expression), auth: auth}
	value, err := p.parseOr()
	if err != nil || p.pos != len(p.expr) {
		return false
	}
	return value
}

type securityParser struct {
	expr string
	pos  int
	auth map[string]bool
}

func (p *securityParser) skipSpace() {
	for p.pos < len(p.expr) && unicode.IsSpace(rune(p.expr[p.pos])) {
		p.pos++
	}
}

func (p *securityParser) parseOr() (bool, error) {
	left, err := p.parseAnd()
	if err != nil {
		return false, err
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.expr) || p.expr[p.pos] != '|' {
			return left, nil
		}
		p.pos++
		right, err := p.parseAnd()
		if err != nil {
			return false, err
		}
		left = left || right
	}
}

func (p *securityParser) parseAnd() (bool, error) {
	left, err := p.parseUnary()
	if err != nil {
		return false, err
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.expr) || p.expr[p.pos] != '&' {
			return left, nil
		}
		p.pos++
		right, err := p.parseUnary()
		if err != nil {
			return false, err
		}
		left = left && right
	}
}

func (p *securityParser) parseUnary() (bool, error) {
	p.skipSpace()
	if p.pos < len(p.expr) && p.expr[p.pos] == '!' {
		p.pos++
		value, err := p.parseUnary()
		return !value, err
	}
	return p.parsePrimary()
}

func (p *securityParser) parsePrimary() (bool, error) {
	p.skipSpace()
	if p.pos >= len(p.expr) {
		return false, fmt.Errorf("unexpected end of security expression")
	}
	if p.expr[p.pos] == '(' {
		p.pos++
		value, err := p.parseOr()
		if err != nil {
			return false, err
		}
		p.skipSpace()
		if p.pos >= len(p.expr) || p.expr[p.pos] != ')' {
			return false, fmt.Errorf("missing closing parenthesis")
		}
		p.pos++
		return value, nil
	}
	start := p.pos
	for p.pos < len(p.expr) {
		c := p.expr[p.pos]
		if unicode.IsSpace(rune(c)) || c == '&' || c == '|' || c == ')' || c == '(' {
			break
		}
		p.pos++
	}
	if start == p.pos {
		return false, fmt.Errorf("expected authorization label")
	}
	label := strings.TrimSpace(p.expr[start:p.pos])
	return p.auth[label], nil
}
