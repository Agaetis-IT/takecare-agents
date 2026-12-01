// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package scenarios holds the JSON Schema of a scenario file (spec 14 §2),
// embedded for the player (internal/player), and the scenario files beside
// it, one <id>.yaml per scenario, embedded for the takecare command's
// training ground (spec 13 §13.3), which plays them at its own version.
package scenarios

import "embed"

// Files are the scenario files, <id>.yaml.
//
//go:embed *.yaml
var Files embed.FS

// Schema is schema.json.
//
//go:embed schema.json
var Schema []byte
