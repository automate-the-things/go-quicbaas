// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package sdlc

import "strings"

// =============================================================================
// Model families — the independence rule's unit
// =============================================================================
//
// A review is independent when the reviewer's model family differs from the
// family that wrote the code. The family is derived from the backend first
// and the model name second, so an unknown backend with a recognisable model
// still classifies.
//
// THE FAMILIES ARE CONFIGURATION (sdlc.inference.families), not this
// package's: the factory names no provider and no model. See Inference.
//
// THE FAMILY IS THE MODEL'S LINEAGE, NOT ITS HOST. A model served by a local
// model server is as independent of another lineage as the same model served
// by its vendor, and the independence rule asks only "did a different family
// judge this change". A runtime that runs any model belongs to no family's
// backend list: the family of its session is its model's.

// ModelFamily returns the family of a backend/model pair under the installed
// inference configuration, or empty when neither identifies one.
func ModelFamily(backend, model string) string {
	return currentInference().Family(backend, model)
}

// bareModelName strips a provider prefix ("<provider>/<model>" →
// "<model>").
func bareModelName(model string) string {
	if idx := strings.LastIndex(model, "/"); idx >= 0 {
		return model[idx+1:]
	}
	return model
}
