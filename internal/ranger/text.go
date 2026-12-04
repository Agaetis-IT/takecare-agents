// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"errors"
	"regexp"
	"strings"
)

// The record's masking (spec 16 §9): what the operator writes into a
// conversation's record is masked in Go, by the Ranger's patterns, at
// every Ranger level. The gateway masks what reaches the model; this masks
// what is stored. The card and email builtins are the gateway's, so their
// equivalents are written here and checked on the guard corpus's samples
// (spec 16 §16, question 4); the phone and social security patterns are
// TakeCare's own and run as they are.
const (
	// CardToken and EmailToken are the gateway builtins' replacements;
	// MaskToken is every other pattern's.
	CardToken  = "<CREDIT_CARD>"
	EmailToken = "<EMAIL_ADDRESS>"
	MaskToken  = "<masked>"

	// Card takes 13 to 19 digits starting 2 to 6 (the card networks'
	// first digits: Unix times and nanosecond counts start with 1), each
	// digit optionally after one space or dash; the number must pass the
	// Luhn check (cardMatch). It starts at a line's start or after a
	// character that is neither a letter, a digit, an underscore nor a
	// point, which is kept: no decimal fraction is ever one.
	Card = `(?:(?m:^)|[^0-9A-Za-z_.])([2-6](?:[ -]?[0-9]){12,18})\b`

	// Email takes an address: a local part, an @, and a domain with a
	// dot and a top-level label of two letters at least.
	Email = `[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}\b`
)

var (
	cardRe     = regexp.MustCompile(Card)
	emailRe    = regexp.MustCompile(Email)
	ownRe      = compileAll(append(append([]string{}, PhonePatterns...), SsnPatterns...))
	shippedAll = shippedForms()
)

func compileAll(src []string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(src))
	for _, s := range src {
		out = append(out, regexp.MustCompile(s))
	}
	return out
}

type shippedForm struct {
	name       string
	refuse     *regexp.Regexp
	maskWholly *regexp.Regexp
}

func shippedForms() []shippedForm {
	out := make([]shippedForm, 0, len(ShippedPatterns))
	for _, p := range ShippedPatterns {
		out = append(out, shippedForm{p.Name, regexp.MustCompile(p.Regex), regexp.MustCompile(p.MaskRegex())})
	}
	return out
}

// Text masks and filters the text the operator stores: the four builtins
// always (the record is masked whatever the Ranger's list says, spec 16
// §9), the shipped secret shapes, and the customer's own masking and
// filtering patterns.
type Text struct {
	mask   []*regexp.Regexp
	refuse []namedRe
	// broken says a customer's masking pattern does not compile in Go: no
	// text is then kept (fail closed), since what it would have masked is
	// unknown. brokenFilter names a filtering pattern that does not: every
	// question is then refused by it.
	broken       bool
	brokenFilter string
}

type namedRe struct {
	name string
	re   *regexp.Regexp
}

// NewText builds the masking of the record from the Ranger's patterns:
// masking, the customer's masking patterns; filtering, the customer's
// filtering patterns; shipped, whether the shipped secret shapes refuse a
// question.
func NewText(masking, filtering []string, filteringNames []string, shipped bool) *Text {
	t := &Text{}
	for _, src := range masking {
		re, err := regexp.Compile(src)
		if err != nil {
			t.broken = true
			continue
		}
		t.mask = append(t.mask, re)
	}
	for i, src := range filtering {
		name := "a filtering pattern"
		if i < len(filteringNames) {
			name = filteringNames[i]
		}
		re, err := regexp.Compile(src)
		if err != nil {
			if t.brokenFilter == "" {
				t.brokenFilter = name
			}
			continue
		}
		t.refuse = append(t.refuse, namedRe{name, re})
	}
	if shipped {
		for _, f := range shippedAll {
			t.refuse = append(t.refuse, namedRe{f.name, f.refuse})
		}
	}
	return t
}

// ErrUnmaskable is why a text is not kept: a customer's pattern does not
// compile in Go, so what it would mask is unknown.
var ErrUnmaskable = errors.New("a pattern of the Ranger does not compile in Go: the text is not kept")

// Refused names the first rule a question breaks, empty when it breaks
// none: a shipped secret shape or a customer's filtering pattern. The
// match itself is never returned. A filtering pattern Go cannot compile
// refuses every question (fail closed).
func (t *Text) Refused(text string) string {
	if t.brokenFilter != "" {
		return t.brokenFilter
	}
	for _, r := range t.refuse {
		if r.re.MatchString(text) {
			return r.name
		}
	}
	return ""
}

// Mask returns the text masked: the shipped shapes whole, cards, emails,
// phone and social security numbers, then the customer's patterns. It
// returns ErrUnmaskable, and no text, when a customer's pattern could not
// be compiled.
func (t *Text) Mask(text string) (string, error) {
	if t.broken {
		return "", ErrUnmaskable
	}
	for _, f := range shippedAll {
		text = f.maskWholly.ReplaceAllLiteralString(text, MaskToken)
	}
	text = cardRe.ReplaceAllStringFunc(text, cardMatch)
	text = emailRe.ReplaceAllLiteralString(text, EmailToken)
	for _, re := range ownRe {
		text = re.ReplaceAllStringFunc(text, keepLead)
	}
	for _, re := range t.mask {
		text = re.ReplaceAllLiteralString(text, MaskToken)
	}
	return text, nil
}

// cardMatch replaces a match of Card that passes the Luhn check, keeping
// the character before it.
func cardMatch(m string) string {
	sub := cardRe.FindStringSubmatchIndex(m)
	num := m[sub[2]:sub[3]]
	if !luhn(num) {
		return m
	}
	return m[:sub[2]] + CardToken + m[sub[3]:]
}

// keepLead replaces a match of the phone and social security patterns,
// keeping the one character some of them take before the number (their
// stand-in for a lookbehind): a number starts with a digit or a +, and a
// parenthesis kept leaks nothing.
func keepLead(m string) string {
	if m != "" && !strings.ContainsAny(m[:1], "+0123456789") {
		return m[:1] + MaskToken
	}
	return MaskToken
}

// luhn checks a card number's digits, separators ignored.
func luhn(s string) bool {
	sum, n := 0, 0
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			continue
		}
		d := int(c - '0')
		if n%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		n++
	}
	return n >= 13 && sum%10 == 0
}
