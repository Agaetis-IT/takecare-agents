# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
#
# How a pull request's body names its issues, shared by hack/merge-pr.sh and
# hack/check-roadmap.sh. The body is untrusted: it is only ever jq input, and
# what comes out of here is issue numbers and fixed sentences, never its text.

# The body as a reader sees it: no carriage return, no HTML comment. Split,
# not gsub, which costs jq 1.7 several times the CPU on whole bodies.
def visible:
  (. // "") | split("\r") | join("") | split("<!--")
  | (.[0] // "") + (.[1:] | map(split("-->")[1:] | join("-->")) | join(""));
# What is left outside pairs of a delimiter; an unpaired one hides nothing.
def outside(mark):
  split(mark) | . as $p | [range($p | length) | select(. % 2 == 0 or . == ($p | length) - 1) | $p[.]] | join(" ");
# The lines that may name an issue, without code: GitHub reads no keyword there.
def prose:
  visible | outside("```") | split("\n")[] | select(contains(" #") or contains("\t#")) | outside("`");

# GitHub's closing keywords, anywhere in the text, one per issue
# ("Closes #1, closes #2").
def closing: "(?<![\\w-])(?i:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?[ \\t]+#";
def closes: [prose | scan(closing + "([1-9][0-9]*)")[0] | tonumber] | unique;
# "Closes #1, #2" closes #1 only: the issues it leaves open.
def left_open:
  ([prose | scan(closing + "[1-9][0-9]*((?:[ \\t]*(?:,|&|and)[ \\t]*#[1-9][0-9]*)+)")[0]
    | scan("[0-9]+") | tonumber] | unique) - closes;
# "Refs #1" or "Refs #1, #2", less the issues the body closes.
def refs:
  ([prose | scan("(?<![\\w-])(?i:refs?):?[ \\t]+(#[1-9][0-9]*(?:[ \\t]*(?:,|&|and)[ \\t]*#[1-9][0-9]*)*)")[0]
    | scan("[0-9]+") | tonumber] | unique) - closes;

# The issues a commit message closes. It is plain text: code and comments
# mean nothing there, so a keyword inside them counts too.
def message_closes: [(. // "") | scan(closing + "([1-9][0-9]*)")[0] | tonumber] | unique;

# A text that says something: not empty, "none", "nothing" or "n/a".
def says_something:
  ascii_downcase | gsub("[\\s*_`.!-]"; "") | IN("", "none", "nothing", "n/a", "na") | not;
# The texts after "LEAD:" on lines of their own, LEAD a regular expression.
def lines_of(lead):
  [visible | split("\n")[] | capture("(?i)^\\s*(?:[-*]\\s+)?" + lead + ":(?<text>.*)$").text];

# Why the body is refused; empty when it is accepted.
def problems:
  . as $body | refs as $refs
  | (left_open[] | "#\(.) follows a closing keyword it does not have: write Closes #\(.) (GitHub closes one issue per keyword)"),
    ($refs[] as $n | $body | lines_of("remaining on #\($n)")
      | if length == 0 then "Refs #\($n) needs a line \"Remaining on #\($n): <what is left>\""
        elif any(.[]; says_something) then empty
        else "nothing remains on #\($n): write Closes #\($n) instead of Refs" end),
    (if ($refs | length) + (closes | length) > 0 then empty
      elif any(lines_of("no issue")[]; says_something) then empty
      else "the body has none of \"Closes #N\", \"Refs #N\" with \"Remaining on #N: <text>\", \"No issue: <reason>\"" end);
