// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package grids holds the Psy's scoring grids (spec 15 §4), one
// <role>.yaml per role, the model families the judge is checked against
// (models.yaml, spec 15 §6.1) and the JSON Schema of the judge's answer
// (judge.schema.json, spec 15 §6.3), embedded for the scenario player's
// judge (internal/judge).
package grids

import "embed"

// Files are the grids and models.yaml.
//
//go:embed *.yaml
var Files embed.FS

// JudgeSchema is judge.schema.json.
//
//go:embed judge.schema.json
var JudgeSchema []byte
