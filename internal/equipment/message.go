// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/agaetis-it/takecare-agents/api/v1alpha1"
)

// MaxMessage bounds the Equipped condition's message (spec 18 §5.5).
const MaxMessage = 1024

const (
	separator = "; "
	morePre   = "and "
	moreSuf   = " more"
)

var reasons = []string{
	v1alpha1.ReasonNotListed, v1alpha1.ReasonDigestNotListed, v1alpha1.ReasonNotDiscovered,
	v1alpha1.ReasonNotPinnable, v1alpha1.ReasonInstructionsNotListed,
}

// Message is the Equipped condition's message: each piece left out, or
// that would be, on one line, "mcpServer <connector>: <reason> (<detail>)"
// or "instructions: <reason> (<detail>)", cut at MaxMessage with how many
// more. A report connector is not in it: it is never left out.
func Message(refusals []Refusal) string {
	items := make([]string, 0, len(refusals))
	for _, f := range refusals {
		if f.Kept {
			continue
		}
		item := string(f.Piece)
		if f.Connector != "" {
			item += " " + f.Connector
		}
		item += ": " + f.Reason
		if f.Detail != "" {
			item += " (" + f.Detail + ")"
		}
		items = append(items, item)
	}
	out := ""
	for i, item := range items {
		next := item
		if i > 0 {
			next = out + separator + item
		}
		rest := len(items) - i - 1
		tail := ""
		if rest > 0 {
			tail = separator + morePre + strconv.Itoa(rest) + moreSuf
		}
		if len(next)+len(tail) > MaxMessage {
			cut := morePre + strconv.Itoa(len(items)-i) + moreSuf
			if out == "" {
				return cut
			}
			return out + separator + cut
		}
		out = next
	}
	return out
}

// Refused is one piece read back from a role's Equipped message.
type Refused struct {
	Piece     v1alpha1.EquipmentPiece
	Connector string
	Reason    string
}

// ParseMessage reads back what Message wrote: the pieces it names, and
// how many more it cut. An item it does not know is skipped.
func ParseMessage(msg string) (pieces []Refused, more int, err error) {
	if msg == "" {
		return nil, 0, nil
	}
	for item := range strings.SplitSeq(msg, separator) {
		if n, ok := strings.CutPrefix(item, morePre); ok {
			if n, ok = strings.CutSuffix(n, moreSuf); ok {
				if more, err = strconv.Atoi(n); err != nil {
					return nil, 0, fmt.Errorf("read the refusals' count %q: %w", item, err)
				}
				continue
			}
		}
		head, rest, ok := strings.Cut(item, ": ")
		if !ok {
			continue
		}
		reason, _, _ := strings.Cut(rest, " ")
		if !slices.Contains(reasons, reason) {
			continue
		}
		piece, connector, _ := strings.Cut(head, " ")
		switch v1alpha1.EquipmentPiece(piece) {
		case v1alpha1.PieceMCPServer, v1alpha1.PieceInstructions:
			pieces = append(pieces, Refused{Piece: v1alpha1.EquipmentPiece(piece), Connector: connector, Reason: reason})
		}
	}
	return pieces, more, nil
}
