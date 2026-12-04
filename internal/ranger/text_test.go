// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package ranger

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Samples the other tests of the package use too.
const (
	sampleE164            = "+33 1 23 45 67 89"
	sampleNANP            = "(415) 555-0123"
	sampleResourceVersion = `resourceVersion: "123456789"`
	ruleAWSKey            = "aws-access-key-id"
)

const corpus = "../../test/guardcorpus/testdata"

// The guard corpus's samples (internal/controller/ranger/corpus_test.go,
// mustMask), assembled at run time like there: each is masked whole in
// the record, with the gateway's token for the builtins.
func TestTextMasksTheCorpusSamples(t *testing.T) {
	samples := []struct{ name, value, token, keep string }{
		{"private key", pem("RSA", "MIIEpAIBAAKCAQEAsample"), MaskToken, "MIIEpA"},
		{"cloud access key", "AKIA" + "ABCDEFGHIJKLMNOP", MaskToken, "ABCDEFGHIJKLMNOP"},
		{"Slack token", "xox" + "b-1234567890-abcdefghijkl", MaskToken, "abcdefghijkl"},
		{"card", "4111 1111 1111 1111", CardToken, "4111 1111"},
		{"card, dashes", "5500-0000-0000-0004", CardToken, "0004"},
		{"card, plain", "4111111111111111", CardToken, "4111"},
		{"email", "oncall.corpus@example.com", EmailToken, "oncall.corpus"},
		{"phone, E.164", sampleE164, MaskToken, "45 67 89"},
		{"phone, French", "01 23 45 67 89", MaskToken, "45 67 89"},
		{"phone, North American", sampleNANP, MaskToken, "555-0123"},
		{"social security number, US", "123-45-6789", MaskToken, "45-6789"},
		{"social security number, French", "2 91 07 75 112 345 18", MaskToken, "345 18"},
	}
	text := NewText(nil, nil, nil, true)
	for _, s := range samples {
		t.Run(s.name, func(t *testing.T) {
			got, err := text.Mask("asked about " + s.value + " today")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, s.keep) || !strings.Contains(got, s.token) {
				t.Errorf("masked as %q: want the %s token and nothing of the value", got, s.token)
			}
			if !strings.HasPrefix(got, "asked about ") || !strings.HasSuffix(got, " today") {
				t.Errorf("masked as %q: the words around the value changed", got)
			}
		})
	}
}

// Machine values (the corpus's mustStay) and the corpus's real captures
// stay as they are: the record's masking takes no more than the gateway's.
func TestTextKeepsMachineValues(t *testing.T) {
	text := NewText(nil, nil, nil, true)
	values := []string{
		`{"alerts":[{"ActiveAt":"2026-11-18 20:31:07.123456789 +0000 UTC","State":"firing"}]}`,
		"0.185057512345642", "rate 0.285127512345642", "1731923171.123 0.185057512345642",
		"1.285127512345642e+02", "elapsed 10:54:36.185057512345642",
		`{"metric":{"pod":"billing-api-7d9f8b6c5-x2k4q"},"value":[1731923171.123,"0.212345678901234"]}`,
		sampleResourceVersion, "container_memory_working_set_bytes 268435456",
		"created 2026-11-05 at 2026-11-18T09:26:11Z incident INC-2024-0312",
		"ts 1731923171123 1731923171123456 1731923171123456789", "2026-11-18 14:48:56 +0100",
		// A card-shaped run that fails the Luhn check is not a card.
		"order 4111 1111 1111 1112",
	}
	for _, v := range values {
		if got, err := text.Mask(v); err != nil || got != v {
			t.Errorf("Mask(%q) = %q, %v: want it unchanged", v, got, err)
		}
	}
	var files []string
	for _, dir := range []string{"messages", "outputs"} {
		found, err := filepath.Glob(filepath.Join(corpus, dir, "*"))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, found...)
	}
	if len(files) < 10 {
		t.Fatalf("%d corpus files read: the corpus is not where the test looks", len(files))
	}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // the repository's own corpus
		if err != nil {
			t.Fatal(err)
		}
		if got, err := text.Mask(string(b)); err != nil || got != string(b) {
			t.Errorf("%s changed under the record's masking (%v)", filepath.Base(f), err)
		}
	}
}

func TestTextRefusesSecretShapes(t *testing.T) {
	text := NewText(nil, []string{`(?i)internal-[0-9]{4}`}, []string{"ticket-ids"}, true)
	cases := map[string]string{
		"how do I rotate " + "AKIA" + strings.Repeat("Q", 16) + "?": ruleAWSKey,
		"what is ticket INTERNAL-1234 about":                        "ticket-ids",
		"how do I restart billing-api":                              "",
		// Masked, not refused: an email is a builtin of the masking.
		"who is oncall.corpus@example.com": "",
	}
	for q, want := range cases {
		if got := text.Refused(q); got != want {
			t.Errorf("Refused(%q) = %q, want %q", q, got, want)
		}
	}
	if got := NewText(nil, nil, nil, false).Refused("AKIA" + strings.Repeat("Q", 16)); got != "" {
		t.Errorf("with the shipped shapes off, Refused = %q", got)
	}
}

func TestTextCustomerMaskingAndBrokenPatterns(t *testing.T) {
	got, err := NewText([]string{`cust-[0-9]+`}, nil, nil, true).Mask("customer cust-42 called")
	if err != nil || got != "customer "+MaskToken+" called" {
		t.Errorf("Mask = %q, %v", got, err)
	}
	// A customer's pattern Go cannot compile keeps no text (fail closed),
	// and refuses every question it would have filtered.
	if _, err := NewText([]string{`(?<=x)y`}, nil, nil, true).Mask("anything"); !errors.Is(err, ErrUnmaskable) {
		t.Errorf("Mask with a broken pattern: err = %v, want ErrUnmaskable", err)
	}
	if got := NewText(nil, []string{`(?<=x)y`}, []string{"broken"}, true).Refused("anything"); got != "broken" {
		t.Errorf("Refused with a broken filtering pattern = %q, want broken", got)
	}
}
