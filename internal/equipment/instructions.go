// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package equipment

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// Part is one part of a role's instruction set (spec 18 §3.3): a file the
// role embeds, or a sentence its rendering holds as a Go constant, that
// reaches the model's input. Name is the file's path in the repository,
// or the path of the Go file and the sentence's name after a "#".
type Part struct {
	Name string
	Text string
}

// Exclusion is a file a role package embeds that is not text for the
// model, and why (spec 18 §3.3).
type Exclusion struct {
	Name   string
	Reason string
}

// InstructionSetDigest is the digest of a role's instruction set: SHA-256
// over the parts in their order, each written as the length of its name,
// its name, the length of its text and its text, lengths as 8-byte
// big-endian integers.
func InstructionSetDigest(parts []Part) string {
	h := sha256.New()
	var n [8]byte
	for _, p := range parts {
		for _, s := range []string{p.Name, p.Text} {
			binary.BigEndian.PutUint64(n[:], uint64(len(s)))
			h.Write(n[:])
			h.Write([]byte(s))
		}
	}
	return DigestPrefix + hex.EncodeToString(h.Sum(nil))
}
