// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agaetis-it/takecare-agents/internal/mcp"
)

// DigestPrefix starts every digest of the equipment list.
const DigestPrefix = "sha256:"

// ErrDuplicateToolName says a tool set names one tool twice, on one page
// or on two: it has no digest (spec 18 §3.2).
var ErrDuplicateToolName = errors.New("a tool name appears twice")

// ToolSetDigest is the digest of a server's answer to tools/list (ADR
// 0029, spec 18 §3.2): the tools sorted by name, each with the fields
// go-sdk decodes other than display and transport data (name, title,
// description, inputSchema, outputSchema and the keys of
// ToolAnnotations, absent ones omitted, the annotations as go-sdk writes
// them), as a JSON array in the JSON Canonicalization Scheme (RFC 8785),
// hashed with SHA-256. Arrays inside a schema keep the server's order.
func ToolSetDigest(tools []mcp.Tool) (string, error) {
	sorted := slices.Clone(tools)
	slices.SortStableFunc(sorted, func(a, b mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
	set := make([]any, 0, len(sorted))
	for i, t := range sorted {
		if i > 0 && sorted[i-1].Name == t.Name {
			return "", fmt.Errorf("%w: %s", ErrDuplicateToolName, t.Name)
		}
		tool, err := toolObject(t)
		if err != nil {
			return "", err
		}
		set = append(set, tool)
	}
	return canonicalDigest(set)
}

// ToolDigest is the digest of one tool, serialized as the tool-set digest
// serializes it: the JCS form of its pinned fields, hashed with SHA-256.
// Two tool sets name the tools that changed between them by it, never by
// their text (spec 18 §6.1).
func ToolDigest(t mcp.Tool) (string, error) {
	tool, err := toolObject(t)
	if err != nil {
		return "", err
	}
	return canonicalDigest(tool)
}

// toolObject is a tool's pinned fields as a JSON value, absent ones
// omitted.
func toolObject(t mcp.Tool) (map[string]any, error) {
	tool := map[string]any{"name": t.Name}
	if t.Title != "" {
		tool["title"] = t.Title
	}
	if t.Description != "" {
		tool["description"] = t.Description
	}
	for key, v := range map[string]any{"inputSchema": t.InputSchema, "outputSchema": t.OutputSchema} {
		if v == nil {
			continue
		}
		d, err := decoded(v)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %s: %w", t.Name, key, err)
		}
		tool[key] = d
	}
	if t.Annotations != nil {
		d, err := decoded(t.Annotations)
		if err != nil {
			return nil, fmt.Errorf("tool %s: annotations: %w", t.Name, err)
		}
		tool["annotations"] = d
	}
	return tool, nil
}

// canonicalDigest is the SHA-256 of a JSON value's JCS form.
func canonicalDigest(v any) (string, error) {
	var buf bytes.Buffer
	if err := canonical(&buf, v); err != nil {
		return "", fmt.Errorf("canonical tool set: %w", err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return DigestPrefix + hex.EncodeToString(sum[:]), nil
}
