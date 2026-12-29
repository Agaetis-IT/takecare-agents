// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package manifests embeds the demo's TakeCare objects (spec 03): the
// TakeCareDemo, the Doc, the Intendant, the Kiné and the Pisteur that
// `make demo-up` applies from this directory and `takecare training up`
// applies from its own binary, at its version.
package manifests

import "embed"

// FS holds the demo's manifests, one object per file.
//
//go:embed *.yaml
var FS embed.FS

// Demo is the TakeCareDemo's file, applied before the takecare chart: its
// controller writes the corpora the corpus servers need to be ready.
const Demo = "demo.yaml"
