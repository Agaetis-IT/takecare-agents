// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package discovery

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// The answer of the metrics add-on's get_rules, as pinned (mcp-prometheus
// v0.17.0 against Prometheus v3.15.0, testdata/mcp-prometheus-v0.17.0):
// "Prometheus Rules:\n" and Go's %+v of client_golang's v1.RulesResult. It is
// a dump, not a contract: the parser is strict, and a shape it does not know
// is a notSeen line, never a guess.
const (
	rulesPrefix = "Prometheus Rules:\n{Groups:["
	rulesNone   = "Prometheus Rules:\n{Groups:[]}"
	rulesSuffix = "}]}]}"
	// The notice the server appends to a cut answer. A quoted value prints
	// its newlines escaped, so it cannot hold the notice.
	rulesTruncated = "\n\n⚠️  RESULT TRUNCATED:"
	// Every item's opening, a rule's or a group's.
	itemOpen = "{Name:"
)

// rule is what the import keeps of an alerting rule: its name, any text
// (Prometheus checks none), and its expression. Labels, annotations, health
// and errors are not kept.
type rule struct {
	Name, Expr string
}

var (
	// The field %+v prints after a rule's Query: a float64 in seconds, 30,
	// 0.5, 1e+06.
	ruleQueryEnd = regexp.MustCompile(`^ Duration:[0-9]+(?:\.[0-9]+)?(?:e\+[0-9]+)? Labels:`)
	// The fields after a rule's annotations, up to its error's text.
	ruleHealth = regexp.MustCompile(`^ Alerts:\[\] Health:[a-z]* LastError:`)
	// The fields after a rule's error, and what may follow the rule: the
	// next rule, the next group or the answer's end.
	ruleEnd = regexp.MustCompile(` EvaluationTime:[^ {}"]+ LastEvaluation:[^{}"]* State:[a-z]*(\})(?: \{Name:|\]\} \{Name:|\]\}\]\}$)`)
	// A group's fields up to its first rule, or to the next group when it
	// holds none. Its name and its file are any text.
	groupHead = regexp.MustCompile(`(?s)^\{Name:.* File:.* Interval:[^ ]+ Rules:\[(\]\} )?$`)

	errTruncated = errors.New("truncated")

	// A group's opening of the shape the import may ask for by name
	// (mcp.RuleGroupAllowed).
	groupOpen = regexp.MustCompile(`^\{Name:([A-Za-z0-9][A-Za-z0-9_.:-]{0,127}) File:`)
)

// groupsBeforeCut reads a truncated get_rules answer: the rule groups it
// printed before the cut, in order, at most limit of them, the last one
// possibly partial; and how many other groups it opened, one whose name
// the import may not ask for (a space, a slash: Prometheus allows them) or
// one past the limit. Those are counted, never named: a name outside the
// shape may be any text. An item is a group when " File:" comes before
// " Query:" and before the next item, a rule when " Query:" comes first;
// an item cut before either is past the last group named, which the
// layer's line on the cut covers. A rule is read whole (readRule), so a
// group's opening in a quoted value names no group; the reading stops at
// the rule the cut is in, or at one of a shape it does not know.
func groupsBeforeCut(text string, limit int) (groups []string, other int) {
	for {
		open := strings.Index(text, itemOpen)
		if open < 0 {
			return groups, other
		}
		text = text[open:]
		item := text
		if next := strings.Index(text[len(itemOpen):], itemOpen); next >= 0 {
			item = text[:len(itemOpen)+next]
		}
		file, query := strings.Index(item, " File:"), strings.Index(item, " Query:")
		if query >= 0 && (file < 0 || query < file) {
			_, rest, ok := readRule(text[query+len(" Query:"):])
			if !ok {
				return groups, other
			}
			text = rest
			continue
		}
		text = text[len(item):]
		if file < 0 {
			continue
		}
		m := groupOpen.FindStringSubmatch(item)
		switch {
		case m == nil:
			other++
		case slices.Contains(groups, m[1]):
		case len(groups) == limit:
			other++
		default:
			groups = append(groups, m[1])
		}
	}
}

// parseRules reads get_rules' answer, item by item, in the order the server
// prints them: a group's fields, then its rules, each read whole
// (readRule), of which it keeps the name and the expression. What is due
// next, a group or a rule, comes from where the item stands, never from
// its text: a rule named "x File:y" is a rule. A rule's name runs to the
// first " Query:". The text of a quoted value (a label's, an annotation's,
// a PromQL string literal's) is never read as an item; any other "{Name:"
// makes the answer unrecognized.
//
// Known limit: the pinned server (mcp-prometheus v0.17.0) quotes values
// only. A group's name, an alert's name, a label's or annotation's name
// (any UTF-8 text in Prometheus 3), a rules file's path and an evaluation
// error print as they are: one that spells out a whole rule and the fields
// around it cannot be told from them, and the import reads that rule, a
// name and an expression. Only a structured answer from the server closes
// it.
func parseRules(res mcp.Result) ([]rule, error) {
	text := res.Text
	if strings.Contains(text, rulesTruncated) {
		return nil, errTruncated
	}
	if text == rulesNone {
		return nil, nil
	}
	if !strings.HasPrefix(text, rulesPrefix) || !strings.HasSuffix(text, rulesSuffix) || len(res.Structured) != 0 {
		return nil, errUnrecognized
	}
	var rules []rule
	text, ok := skipGroupHead(text[len(rulesPrefix):])
	for ok {
		// The text stands at a rule's opening.
		name, body, found := strings.Cut(text[len(itemOpen):], " Query:")
		if !found || name == "" || strings.Contains(name, itemOpen) {
			return nil, errUnrecognized
		}
		expr, rest, read := readRule(body)
		if !read || strings.TrimSpace(expr) == "" {
			return nil, errUnrecognized
		}
		rules = append(rules, rule{Name: name, Expr: strings.TrimSpace(expr)})
		// ruleEnd leaves one of three texts: the answer's end, the next
		// group or the group's next rule.
		if rest == rulesSuffix[1:] {
			return rules, nil
		}
		if next, group := strings.CutPrefix(rest, "]} "); group {
			text, ok = skipGroupHead(next)
		} else {
			text, ok = strings.CutPrefix(rest, " ")
		}
	}
	return nil, errUnrecognized
}

// skipGroupHead skips a group's fields, and any group before it that holds
// no rule, and returns the text from the group's first rule; ok is false
// when no rule follows, or for fields of a shape it does not know.
func skipGroupHead(s string) (rest string, ok bool) {
	for strings.HasPrefix(s, itemOpen) {
		next := strings.Index(s[len(itemOpen):], itemOpen)
		if next < 0 {
			return "", false
		}
		head := groupHead.FindStringSubmatchIndex(s[:len(itemOpen)+next])
		if head == nil {
			return "", false
		}
		s = s[len(itemOpen)+next:]
		if head[2] < 0 {
			return s, true
		}
	}
	return "", false
}

// readRule reads a rule from the start of its expression to its end, and
// returns the expression and what follows the rule; ok is false for a rule
// cut before its end, or of a shape it does not know.
func readRule(s string) (expr, rest string, ok bool) {
	if expr, s, ok = ruleExpr(s); !ok {
		return "", "", false
	}
	if s, ok = skipLabelSet(s); !ok {
		return "", "", false
	}
	if s, ok = strings.CutPrefix(s, " Annotations:"); !ok {
		return "", "", false
	}
	if s, ok = skipLabelSet(s); !ok {
		return "", "", false
	}
	health := ruleHealth.FindString(s)
	if health == "" {
		return "", "", false
	}
	s = s[len(health):]
	// The first end, quoted or not: an error that leaves a quote open there
	// is refused, its quote never paired with one of the next rule.
	end := ruleEnd.FindStringSubmatchIndex(s)
	if end == nil || !closedError(s[:end[0]]) {
		return "", "", false
	}
	return expr, s[end[3]:], true
}

// skipLabelSet skips a label set as prometheus/common prints it,
// {name="value", other="value"}, each value Go-quoted, and returns what
// follows it; ok is false for a value left open, or a quote or a brace
// outside the values.
func skipLabelSet(s string) (rest string, ok bool) {
	if s, ok = strings.CutPrefix(s, "{"); !ok {
		return "", false
	}
	if rest, ok = strings.CutPrefix(s, "}"); ok {
		return rest, true
	}
	for {
		at := strings.IndexAny(s, `"{}`)
		if at < 2 || s[at] != '"' || s[at-1] != '=' {
			return "", false
		}
		value, err := strconv.QuotedPrefix(s[at:])
		if err != nil {
			return "", false
		}
		s = s[at+len(value):]
		if rest, ok = strings.CutPrefix(s, "}"); ok {
			return rest, true
		}
		if s, ok = strings.CutPrefix(s, ", "); !ok {
			return "", false
		}
	}
}

// closedError tells whether a rule's error, printed as it is, closes every
// quote it opens (Prometheus quotes the label values it names in one) and
// holds no item's opening outside them, nor, inside them, one that follows
// an item's end: that span would run from this rule into the next.
func closedError(s string) bool {
	for {
		at := strings.IndexByte(s, '"')
		if at < 0 {
			return !strings.Contains(s, itemOpen)
		}
		value, err := strconv.QuotedPrefix(s[at:])
		if err != nil || strings.Contains(s[:at], itemOpen) || strings.Contains(value, "} "+itemOpen) {
			return false
		}
		s = s[at+len(value):]
	}
}

// ruleExpr reads a rule's expression from the start of s up to the first
// " Duration:<n> Labels:" outside a PromQL string literal, and returns it
// and what follows that field; ok is false when no such field ends it or
// a literal is left open, or a "{Name:" stands outside a literal.
func ruleExpr(s string) (expr, rest string, ok bool) {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote != '`' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case strings.HasPrefix(s[i:], itemOpen):
			// Not PromQL outside a literal (a selector's matchers take =):
			// the dump would print it only in another item.
			return "", "", false
		default:
			if m := ruleQueryEnd.FindStringIndex(s[i:]); m != nil {
				return s[:i], s[i+m[1]:], true
			}
		}
	}
	return "", "", false
}

// sameExpr compares two expressions up to whitespace: Prometheus returns its
// own formatting of a rule's query (a multi-line expression on one line),
// and a Map written by hand or from the chart's YAML holds another.
func sameExpr(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

// workloadKinds is the kind a workload label names; "workload" names any.
var workloadKinds = map[string]string{"deployment": "Deployment", "statefulset": "StatefulSet", "daemonset": "DaemonSet", "cronjob": "CronJob", "workload": ""}

// Label matchers that name one workload or service: label="value", an
// exact match. Any other operator on these labels makes the rule ambiguous.
var (
	exactMatcher = regexp.MustCompile(`\b(service|deployment|statefulset|daemonset|cronjob|workload)\s*=\s*"([^"]*)"`)
	otherMatcher = regexp.MustCompile(`\b(service|deployment|statefulset|daemonset|cronjob|workload)\s*(=~|!=|!~)`)
)

// namedTarget is the one workload or service a rule's expression names:
// its label (service, or a workload label of workloadKinds) and value. ok
// is false when the expression names none, several, or uses another
// operator on them.
func namedTarget(expr string) (label, value string, ok bool) {
	if otherMatcher.MatchString(expr) {
		return "", "", false
	}
	seen := map[[2]string]bool{}
	for _, m := range exactMatcher.FindAllStringSubmatch(expr, -1) {
		seen[[2]string{m[1], m[2]}] = true
	}
	if len(seen) != 1 {
		return "", "", false
	}
	for k := range seen {
		return k[0], k[1], k[1] != ""
	}
	return "", "", false
}
