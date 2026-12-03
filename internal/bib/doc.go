// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

// Package bib builds the Bib's check (ADR 0026, spec 16 §7, §11): from the
// approved list's issuers and callers, the gateway policy a role renders on
// the route its external callers reach. The policy authenticates the
// caller's OIDC JWT, allows only the callers the role serves, limits each
// caller to the role's rate and writes the caller's issuer and subject in
// request headers the gateway sets. A route with no resolved caller gets a
// policy that refuses every call, never an open route.
//
// The package also reads the list again with the rules its CRD declares
// (Validate): the operator never assumes the list it reads was checked when
// it was stored.
package bib
