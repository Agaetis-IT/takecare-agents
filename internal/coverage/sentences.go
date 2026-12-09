// SPDX-FileCopyrightText: 2026 Agaetis
// SPDX-License-Identifier: Apache-2.0

package coverage

import "github.com/agaetis-it/takecare-agents/internal/equipment"

// The blind spots' sentences, which reach the Doc's and the Guide's
// instructions: parts of their instruction sets (spec 18 §3.3). Only these
// and the values they format (names, keys, an error's text) make a blind
// spot.
const (
	// SpotNamespace formats a namespace's blind spot: the place, its key,
	// why.
	SpotNamespace = "The namespace `%s` (%s): %s."
	// SpotEntity formats an entity's blind spot: its key, why.
	SpotEntity = "The entity `%s`: %s."

	WhyNoConnector        = "no connector reads it"
	WhyConnectorsNotGiven = "its connector %s is not given to the agent (never discovered, or no read tool)"
	WhyMapDidNotAnswer    = "the Map did not answer: "
	WhyNotInMap           = "not in the Map"
	WhyNotValidated       = "proposed in the Map, not validated"
	WhyNoSource           = "no kubernetes or azure source in the Map, so no connector reads it"
	WhyItsNamespace       = "its namespace `%s`: %s"
	WhyItsAzure           = "its azure resource `%s`: %s"
	// The Map's problems, as the Doc and the Guide say them.
	WhyNoMapBound    = "no Map connector is bound"
	WhyNoMapGiven    = "no Map connector is given to the agent"
	WhyMapNotGiven   = "the Map connector %s is not given to the agent (never discovered, or no read tool)"
	WhyMapNotAnswers = "the Map connector %s does not answer"
)

// Sentences are the blind spots' sentences, in a fixed order, as parts of
// an instruction set.
func Sentences() []equipment.Part {
	const file = "internal/coverage/sentences.go#"
	return []equipment.Part{
		{Name: file + "SpotNamespace", Text: SpotNamespace},
		{Name: file + "SpotEntity", Text: SpotEntity},
		{Name: file + "WhyNoConnector", Text: WhyNoConnector},
		{Name: file + "WhyConnectorsNotGiven", Text: WhyConnectorsNotGiven},
		{Name: file + "WhyMapDidNotAnswer", Text: WhyMapDidNotAnswer},
		{Name: file + "WhyNotInMap", Text: WhyNotInMap},
		{Name: file + "WhyNotValidated", Text: WhyNotValidated},
		{Name: file + "WhyNoSource", Text: WhyNoSource},
		{Name: file + "WhyItsNamespace", Text: WhyItsNamespace},
		{Name: file + "WhyItsAzure", Text: WhyItsAzure},
		{Name: file + "WhyNoMapBound", Text: WhyNoMapBound},
		{Name: file + "WhyNoMapGiven", Text: WhyNoMapGiven},
		{Name: file + "WhyMapNotGiven", Text: WhyMapNotGiven},
		{Name: file + "WhyMapNotAnswers", Text: WhyMapNotAnswers},
	}
}
