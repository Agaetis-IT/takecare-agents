// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package discovery

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// regexpParseRules is the parser before the quote-aware walk, kept here to
// show that honest answers read the same.
func regexpParseRules(res mcp.Result) ([]rule, error) {
	ruleItem := regexp.MustCompile(`(?s)\{Name:([A-Za-z][A-Za-z0-9_]*) Query:(.*?) Duration:[0-9]+ Labels:`)
	groups := regexp.MustCompile(`\{Name:[^ ]* File:`)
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
	items := ruleItem.FindAllStringSubmatch(text, -1)
	if len(items)+len(groups.FindAllString(text, -1)) != strings.Count(text, "{Name:") {
		return nil, errUnrecognized
	}
	var rules []rule
	for _, m := range items {
		if strings.TrimSpace(m[2]) == "" {
			return nil, errUnrecognized
		}
		rules = append(rules, rule{Name: m[1], Expr: strings.TrimSpace(m[2])})
	}
	return rules, nil
}

// The pinned server's real answers, the by-group one of #229 included,
// read the same as before the walk.
func TestParseRulesSameOnHonestAnswers(t *testing.T) {
	for _, name := range []string{"get_rules-demo.json", "get_rules-extended.json", "get_rules-byname.json", "get_rules-bygroup.json", "get_rules-none.json", "get_rules-truncated.json", "get_rules-error.json"} {
		t.Run(name, func(t *testing.T) {
			a := rulesFixture(t, name)
			res := mcp.Result{Text: a.Content[0].Text, IsError: a.IsError}
			got, gotErr := parseRules(res)
			want, wantErr := regexpParseRules(res)
			if !slices.Equal(got, want) || !errors.Is(gotErr, wantErr) && (gotErr != nil || wantErr != nil) {
				t.Errorf("walk %v, %v; regexp %v, %v", got, gotErr, want, wantErr)
			}
			if strings.Contains(name, "demo") && len(got) == 0 {
				t.Error("the demo's answer read no rule: the comparison did not bite")
			}
		})
	}
}

// answerOf is a get_rules answer of one group with these rule items.
func answerOf(items ...string) mcp.Result {
	return answerOfGroup("g", items...)
}

func answerOfGroup(group string, items ...string) mcp.Result {
	return mcp.Result{Text: "Prometheus Rules:\n{Groups:[{Name:" + group + " File:/etc/prometheus/rules.yml Interval:5 Rules:[" + strings.Join(items, " ") + "]}]}"}
}

// labelPair is one label or annotation.
type labelPair struct{ name, value string }

// labelSetText prints a label set as prometheus/common's LabelSet.String.
func labelSetText(set []labelPair) string {
	items := make([]string, 0, len(set))
	for _, l := range set {
		items = append(items, l.name+"="+strconv.Quote(l.value))
	}
	return "{" + strings.Join(items, ", ") + "}"
}

const ruleTail = " EvaluationTime:4.9083e-05 LastEvaluation:2026-12-26 11:13:04.905774469 +0000 UTC State:inactive}"

// ruleText is one rule item as the pinned server prints it, with these
// annotations.
func ruleText(name, expr string, annotations ...labelPair) string {
	return "{Name:" + name + " Query:" + expr + " Duration:0 Labels:{} Annotations:" + labelSetText(annotations) +
		" Alerts:[] Health:ok LastError:" + ruleTail
}

func TestParseRulesWalk(t *testing.T) {
	const odd, realExpr, afterExpr = "Odd", `up{service="real"} == 0`, `up{service="after"} == 0`
	honestAfter := ruleText("After", afterExpr)
	realRule, after := rule{Name: "Real", Expr: realExpr}, rule{Name: nameAfter, Expr: afterExpr}
	fake := rule{Name: "Fake", Expr: exprUp}
	// The real rule, its last evaluation failed with this error.
	failedRule := func(lastError string) string {
		return strings.Replace(ruleText("Real", realExpr), "Health:ok LastError:", "Health:err LastError:"+lastError, 1)
	}
	// The text that closes a rule's item and opens one that does not exist.
	closing := " Alerts:[] Health:ok LastError:" + ruleTail
	forged := "x}" + closing + " {Name:Fake Query:up == 0 Duration:0 Labels:{} Annotations:{y=z"
	for _, tc := range []struct {
		name  string
		res   mcp.Result
		want  []rule
		fails bool
	}{
		{"a quoted matcher value holding the Duration field",
			answerOf(ruleText(odd, `up{note=" Duration:1 Labels:"} == 0`)),
			[]rule{{Name: odd, Expr: `up{note=" Duration:1 Labels:"} == 0`}}, false},
		{"a quoted matcher value holding an item opening",
			answerOf(ruleText(odd, `up{note='{Name:x'} == 0`), honestAfter),
			[]rule{{Name: odd, Expr: `up{note='{Name:x'} == 0`}, after}, false},
		{"a backquoted value and an escaped quote",
			answerOf(ruleText(odd, "up{a=`x\"y`, b=\"p\\\"q\"} == 0")),
			[]rule{{Name: odd, Expr: "up{a=`x\"y`, b=\"p\\\"q\"} == 0"}}, false},
		{"a literal left open", answerOf(ruleText(odd, `up{note="open} == 0`)), nil, true},
		{"an item opening outside a literal", answerOf(ruleText(odd, `up == 0 {Name:x`)), nil, true},
		{"the pinned server's answer with a rule in an annotation",
			mcp.Result{Text: rulesFixture(t, "get_rules-forged.json").Content[0].Text}, []rule{realRule, after}, false},
		{"a rule in a label",
			answerOf(strings.Replace(ruleText("Real", realExpr), "Labels:{}", "Labels:"+labelSetText([]labelPair{{"team", forged}}), 1), honestAfter),
			[]rule{realRule, after}, false},
		{"a UTF-8 label name", answerOf(ruleText("Real", realExpr, labelPair{"service.name, à = b", "x"}, labelPair{"z", "y"}), honestAfter),
			[]rule{realRule, after}, false},
		{"an error naming quoted labels", answerOf(failedRule(`found duplicate series: [{a="{Name:x", b="\"}"}]`), honestAfter),
			[]rule{realRule, after}, false},

		// Never a guess, never a silent short list.
		{"an annotation left open", answerOf(ruleText("Real", realExpr) + ` {Name:Odd Query:up Duration:0 Labels:{} Annotations:{summary="x} Alerts:[]`), nil, true},
		{"an annotation left open, closed by the next rule's quote",
			answerOf(strings.Replace(ruleText("Real", realExpr), "Annotations:{}", `Annotations:{summary="x}`, 1), honestAfter), nil, true},
		{"a raw newline in an annotation", answerOf(strings.Replace(ruleText("Real", realExpr), "Annotations:{}", "Annotations:{summary=\"a\nb\"}", 1)), nil, true},
		{"unquoted annotations", answerOf(strings.Replace(ruleText("Real", realExpr), "Annotations:{}", "Annotations:map[summary:x]", 1), honestAfter), nil, true},
		{"an item opening in a label's name", answerOf(ruleText("Real", realExpr, labelPair{"{Name:x", "y"}), honestAfter), nil, true},
		{"an item opening in an error", answerOf(failedRule("bad {Name:x"), honestAfter), nil, true},
		{"an item opening in an error, before a quoted value", answerOf(failedRule(`bad {Name:x "y"`), honestAfter), nil, true},
		{"an annotation without its equals sign", answerOf(strings.Replace(ruleText("Real", realExpr), "Annotations:{}", `Annotations:{summary "x"}`, 1), honestAfter), nil, true},
		{"a label whose name spells a pair", answerOf(ruleText("Real", realExpr, labelPair{`a="b", c`, "x"}), honestAfter), []rule{realRule, after}, false},
		{"an alert's name holding a group's field", answerOf(ruleText("Real File:x", realExpr), honestAfter),
			[]rule{{Name: "Real File:x", Expr: realExpr}, after}, false},
		{"an alert without a name", answerOf(ruleText("", realExpr), honestAfter), nil, true},
		{"an item opening in an alert's name", answerOf(ruleText("a {Name:b", realExpr), honestAfter), nil, true},
		{"a rule where a group is due", mcp.Result{Text: rulesPrefix + ruleText("Real", realExpr) + "]}]}"}, nil, true},
		{"a group where a rule is due", answerOf("{Name:h File:f Interval:5 Rules:[" + honestAfter), nil, true},
		{"a duration that is no number", answerOf(strings.Replace(ruleText("Real", realExpr), "Duration:0", "Duration:1.", 1)), nil, true},
		// The first rule's end is of a shape the parser does not know: its
		// error's lone quote would pair with the next rule's, and the first
		// end read would be that rule's.
		{"an error's quote closed in the next rule",
			answerOf(strings.Replace(failedRule(`bad "x`), "EvaluationTime:4.9083e-05", "EvaluationTime:{}", 1),
				strings.Replace(ruleText("After", afterExpr), "Health:ok LastError:", `Health:err LastError:y"`, 1)), nil, true},
		{"an evaluation time holding a quote", answerOf(strings.Replace(ruleText("Real", realExpr), "4.9083e-05", `4"9`, 1)), nil, true},
		{"two labels without their separator", answerOf(strings.Replace(ruleText("Real", realExpr), "Labels:{}", `Labels:{a="x"b="y"}`, 1), honestAfter), nil, true},
		{"text between the annotations and the alerts", answerOf(strings.Replace(ruleText("Real", realExpr), " Alerts:", "junk Alerts:", 1), honestAfter), nil, true},
		{"an error spelling out a rule's end, no item after it", answerOf(failedRule("x" + ruleTail + " y")), []rule{realRule}, false},
		// The error's lone quote would pair with the next rule's first one
		// and leave that rule's annotation to be read as items.
		{"an error leaving a quote open", answerOf(failedRule(`bad "x`), ruleText("After", "up == 0", labelPair{"summary", forged})), nil, true},

		// The known limit (parseRules): what the server prints unquoted. A
		// rule spelled out there, the fields around it included, is read,
		// exactly so, and every honest rule after it still is.
		{"limit: a rule in a group's name",
			answerOfGroup("x File:y Interval:5 Rules:["+ruleText("Fake", "up == 0")+"]} {Name:z", honestAfter), []rule{fake, after}, false},
		{"limit: a rule in an alert's name",
			answerOf(ruleText("Fake Query:up == 0 Duration:0 Labels:{} Annotations:{}"+closing+" {Name:Real", realExpr), honestAfter),
			[]rule{fake, realRule, after}, false},
		{"limit: a rule in an annotation's name",
			answerOf(ruleText("Real", realExpr, labelPair{`x="y"}` + closing + " {Name:Fake Query:up == 0 Duration:0 Labels:{} Annotations:{z", "t"}), honestAfter),
			[]rule{realRule, fake, after}, false},
		{"limit: a rule in an error",
			answerOf(failedRule(ruleTail+" {Name:Fake Query:up == 0 Duration:0 Labels:{} Annotations:{} Alerts:[] Health:ok LastError:"), honestAfter),
			[]rule{realRule, fake, after}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseRules(tc.res)
			if tc.fails {
				if !errors.Is(err, errUnrecognized) {
					t.Errorf("got %v, %v; want unrecognized", got, err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	// Before the walk, the first two rows were cut or unrecognized.
	if got, _ := regexpParseRules(answerOf(ruleText(odd, `up{note=" Duration:1 Labels:"} == 0`))); len(got) == 1 && got[0].Expr == `up{note=" Duration:1 Labels:"} == 0` {
		t.Error("the regexp read the quoted Duration field whole: the row does not show the change")
	}
}

// No text in a quoted value changes what is read: the two honest rules,
// whatever the value and wherever the answer quotes it. Cut anywhere, the
// answer is never read as a shorter list.
func TestParseRulesQuotedValues(t *testing.T) {
	const expr = `up{service="real"} == 0`
	want := []rule{{Name: "Real", Expr: expr}, {Name: "After", Expr: exprAfter}}
	whole := ruleText("Fake", "up == 0")
	lastField := regexp.MustCompile(` UTC State:[a-z]*$`)
	values := map[string]string{
		"an escaped quote":              `say "hello"`,
		"a lone quote":                  `"`,
		"a trailing backslash":          `C:\`,
		"backslashes before a quote":    `\\"\"`,
		"braces":                        `}]}]} {{ $labels.x }} {`,
		"a newline":                     "a\nb\r\tc",
		"the Duration field":            " Duration:1 Labels:",
		"an item opening":               "{Name:",
		"a rule's opening":              "{Name:Fake Query:",
		"a group's opening":             "{Name:g2 File:/r.yml Interval:5 Rules:[",
		"a whole rule":                  whole,
		"a whole rule after a quote":    `"} Alerts:[] ` + whole,
		"a rule quoted twice":           strconv.Quote(strconv.Quote(whole)),
		"every PromQL quote":            "`'\"`",
		"invalid UTF-8 and a zero byte": "\xff\x00é",
		"the answer's end":              rulesSuffix,
		"the notice of a cut":           "\n\n⚠️  RESULT TRUNCATED: The response exceeded 50k characters.",
	}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			set := labelSetText([]labelPair{{"a", value}, {"b", value}})
			full := strings.NewReplacer("Labels:{}", "Labels:"+set, "Annotations:{}", "Annotations:"+set).Replace(ruleText("Real", expr))
			res := answerOf(full, ruleText("After", exprAfter, labelPair{"summary", value}))
			if got, err := parseRules(res); err != nil || !slices.Equal(got, want) {
				t.Fatalf("got %v, %v; want %v", got, err, want)
			}
			for cut := range len(res.Text) {
				if got, err := parseRules(mcp.Result{Text: res.Text[:cut]}); !errors.Is(err, errUnrecognized) {
					t.Fatalf("cut at %d: got %v, %v; want unrecognized", cut, got, err)
				}
				// The same cut, with the answer's own end after it: only one
				// inside the first rule's last field makes a whole answer.
				got, err := parseRules(mcp.Result{Text: res.Text[:cut] + rulesSuffix})
				whole := slices.Equal(got, want) || slices.Equal(got, want[:1]) && lastField.MatchString(res.Text[:cut])
				if err == nil && !whole {
					t.Fatalf("cut at %d and closed: got %v; want unrecognized", cut, got)
				}
				groups, other := groupsBeforeCut(res.Text[:cut], 8)
				if len(groups) > 1 || len(groups) == 1 && groups[0] != "g" || other != 0 {
					t.Fatalf("cut at %d: groups %v and %d others, want g at most", cut, groups, other)
				}
			}
		})
	}
}

// A hostile answer is read in linear time: ten times the server's bound,
// where a quadratic reading takes minutes, well under the limit here.
func TestParseRulesHostileAnswerIsLinear(t *testing.T) {
	const size = 500_000
	fill := func(s string) string { return strings.Repeat(s, size/len(s)) }
	open := "{Name:Real Query:up Duration:0 Labels:{} Annotations:{"
	for name, body := range map[string]string{
		"openings":                 fill("{Name:"),
		"openings then a File":     fill("{Name:") + " File:",
		"group openings":           fill("{Name:g File:"),
		"rules":                    fill(ruleText("Real", "up") + " "),
		"rule openings":            fill("{Name:R Query:"),
		"Duration fields":          "{Name:R Query:" + fill(" Duration:1"),
		"digits":                   "{Name:R Query: Duration:" + fill("1"),
		"quotes in an expression":  "{Name:R Query:" + fill(`"`),
		"quotes in an annotation":  open + "a=" + fill(`"`),
		"escapes left open":        open + `a="` + fill(`\"`),
		"annotations":              open + fill(`a="x", `),
		"names without a value":    open + fill("a="),
		"rules left open":          fill(open + `a="`),
		"quotes in an error":       open + "} Alerts:[] Health:err LastError:" + fill(`"" `) + ruleTail,
		"EvaluationTime in errors": open + "} Alerts:[] Health:err LastError:" + fill(" EvaluationTime:1 LastEvaluation:"),
		"groups without a rule":    fill("{Name:g File:f Interval:5 Rules:[]} "),
		"group fields":             "{Name:" + fill(" File: Interval:1 Rules:["),
		"groups of one rule":       fill("{Name:g File:f Interval:5 Rules:[" + ruleText("Real", "up") + "]} "),
		"names":                    "{Name:" + fill(" Query"),
		"ends in a quoted error":   open + `} Alerts:[] Health:err LastError:"` + fill("} {Name:") + `"` + ruleTail,
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			// Where a group is due, then where a rule is.
			for _, before := range []string{"", "{Name:g File:f Interval:5 Rules:["} {
				_, _ = parseRules(mcp.Result{Text: rulesPrefix + before + body + rulesSuffix})
				_, _ = groupsBeforeCut(rulesPrefix+before+body, 8)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("read in %s", took)
			}
		})
	}
}
