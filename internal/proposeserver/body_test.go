// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package proposeserver

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// wantBody is the description the draft tests' call gets: their files
// appFile and newFile, their text "The plan.".
func wantBody(repo string) string {
	return "The TakeCare Mécano proposes this change to `" + repo + "`, on the branch `" + branch + "`.\n\n" +
		"Files changed:\n\n```text\n" + appFile + "\n" + newFile + "\n```\n\n" +
		"The Mécano's description, as it wrote it:\n\n```text\nThe plan.\n```\n\n---\n" + Footer
}

// fencedText returns the content of the last fenced code block of body
// that ends right before the footer, read as CommonMark does: the
// opening fence's backticks, then every line up to a line of at least as
// many backticks (after up to three spaces) and nothing else.
func fencedText(t *testing.T, body string) string {
	t.Helper()
	rest, ok := strings.CutSuffix(body, "\n\n---\n"+Footer)
	if !ok {
		t.Fatalf("the body does not end with the footer, outside any block:\n%s", body)
	}
	head, _, ok := strings.Cut(rest, "The Mécano's description, as it wrote it:\n\n")
	if !ok || !strings.HasPrefix(head, "The TakeCare Mécano proposes this change to `") {
		t.Fatalf("the body does not start with the server's header:\n%s", body)
	}
	_, block, _ := strings.Cut(rest, "The Mécano's description, as it wrote it:\n\n")
	lines := strings.Split(block, "\n")
	open := strings.TrimSuffix(lines[0], "text")
	if len(open) < 3 || strings.Trim(open, "`") != "" {
		t.Fatalf("no fence opens the description: %q", lines[0])
	}
	for i, l := range lines[1:] {
		trimmed := strings.TrimLeft(l, " ")
		if len(l)-len(trimmed) > 3 {
			continue
		}
		if run := strings.TrimRight(trimmed, " \t\r"); len(run) >= len(open) && strings.Trim(run, "`") == "" {
			if i+2 != len(lines) {
				t.Fatalf("line %d closes the fence before the footer:\n%s", i+1, body)
			}
			return strings.Join(lines[1:i+1], "\n")
		}
	}
	t.Fatalf("the fence is never closed:\n%s", body)
	return ""
}

// Whatever the model writes stays inside the fence, verbatim, and the
// footer stays outside it.
func TestPRBody(t *testing.T) {
	for name, text := range map[string]string{
		"HTML":                 `<img src="https://x.example/p.png"> <a href="https://x.example">here</a> <details><summary>s</summary>x</details>`,
		"an image":             "![logo](https://x.example/p.png)",
		"a reference image":    "![logo][1]\n\n[1]: https://x.example/p.png",
		"a link":               "[the release notes](https://x.example/notes)",
		"a mention":            "Thanks @someone for the review.",
		"a team mention":       "cc @acme/platform",
		"an autolink":          "<https://x.example/a>",
		"a bare URL":           "See https://x.example/a and www.x.example.",
		"a quick action":       "/merge\n/approve\n/assign @someone",
		"three backticks":      "Before\n```\n<img src=\"https://x.example/p.png\">\n```\nAfter",
		"four backticks":       "````\n@someone\n````",
		"an indented fence":    "   ```````\n![x](https://x.example/p.png)",
		"a long run in a line": "a `````````` b\n```",
		"a footer of its own":  "\n---\n" + Footer,
		"empty":                "",
		"CRLF line endings":    "one\r\n```\r\ntwo\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			body := prBody(ghRepo, branch, []File{{Path: appFile}}, text)
			got := fencedText(t, body)
			want := strings.TrimSuffix(text, "\n")
			if got != want {
				t.Errorf("fenced text %q, want %q verbatim", got, want)
			}
		})
	}
}

// A path holding backticks stays inside its own fence too.
func TestPRBodyPaths(t *testing.T) {
	body := prBody(ghRepo, branch, []File{{Path: "deploy/a```b.yaml"}, {Path: appFile}}, "x")
	if !strings.Contains(body, "Files changed:\n\n````text\ndeploy/a```b.yaml\n"+appFile+"\n````\n") {
		t.Errorf("files block:\n%s", body)
	}
}

func TestPRTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Upgrade cert-manager to 1.15":       "Upgrade cert-manager to 1.15",
		"cc @acme/platform and @someone":     "cc " + fullWidthAt + "acme/platform and " + fullWidthAt + "someone",
		"<img src=x> Upgrade <b>ingress</b>": "img src=x Upgrade bingress/b",
	} {
		if got := prTitle(in); got != want {
			t.Errorf("prTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// A body with a line starting with a slash is refused before any write,
// on both forges: a forge that finds quick actions line by line would run
// it despite the fence. A slash elsewhere in a line is accepted.
func TestSlashLineRefused(t *testing.T) {
	withBody := func(repo, body string) map[string]any {
		a := args(repo)
		a[keyBody] = body
		return a
	}
	for name, body := range map[string]string{
		"first line":             "/ready",
		"after a fence":          "The plan.\n```\n/ready",
		"after spaces":           "The plan.\n   /label ~deploy",
		"after a tab":            "The plan.\n\t/assign_reviewer @someone",
		"after a CR":             "The plan.\r/draft",
		"after a no-break space": "The plan.\n" + string(rune(0xa0)) + "/merge",
	} {
		t.Run(name, func(t *testing.T) {
			gh, gl := newFakeGitHub(), newFakeGitLab()
			text, isErr := propose(t, gitHub(t, gh, 5*time.Second), withBody(ghRepo, body))
			wantRefused(t, text, isErr, CodeArguments)
			text, isErr = propose(t, gitLab(t, gl), withBody(glProject, body))
			wantRefused(t, text, isErr, CodeArguments)
			if w := slices.Concat(gh.writes(), gl.writes()); len(w) != 0 {
				t.Errorf("refused, yet wrote %v", w)
			}
		})
	}
	gl := newFakeGitLab()
	if text, isErr := propose(t, gitLab(t, gl), withBody(glProject, "Bump apps/x/hpa.yaml and/or the chart: 1/2 done.")); isErr {
		t.Errorf("a slash inside a line refused: %s", text)
	}
}

// The title the forge receives is the server's, on both forges; a title
// left empty by it is refused before any write.
func TestTitleSentToTheForges(t *testing.T) {
	mention := func(repo string) map[string]any {
		a := args(repo, file(appFile))
		a[keyTitle] = "Upgrade <b>x</b> for @acme/platform"
		return a
	}
	want := "Upgrade bx/b for " + fullWidthAt + "acme/platform"
	gh := newFakeGitHub()
	if text, isErr := propose(t, gitHub(t, gh, 5*time.Second), mention(ghRepo)); isErr {
		t.Fatalf("refused: %s", text)
	}
	if pr := gh.bodies[ghPrefix+"/pulls"][0]; pr[keyTitle] != want {
		t.Errorf("GitHub title %v, want %q", pr[keyTitle], want)
	}
	if c := gh.bodies[ghPrefix+"/git/commits"][0]; c[kMessage] != want {
		t.Errorf("GitHub commit message %v, want %q", c[kMessage], want)
	}
	gl := newFakeGitLab()
	if text, isErr := propose(t, gitLab(t, gl), mention(glProject)); isErr {
		t.Fatalf("refused: %s", text)
	}
	if mr := gl.bodies[glPrefix+"/merge_requests"][0]; mr[keyTitle] != "Draft: "+want {
		t.Errorf("GitLab title %v, want %q", mr[keyTitle], "Draft: "+want)
	}

	empty := args(ghRepo)
	empty[keyTitle] = "<>"
	f := newFakeGitHub()
	text, isErr := propose(t, gitHub(t, f, 5*time.Second), empty)
	wantRefused(t, text, isErr, CodeArguments)
	if w := f.writes(); len(w) != 0 {
		t.Errorf("refused, yet wrote %v", w)
	}
}
