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

// Package bootstrapdecode decodes a node configuration from viper while
// keeping the presence of the bootstrap block's bootstrap.seed and
// bootstrap.seed_trust keys, which viper's decoder alone reads as absent when
// they are bare (null).
//
// It is internal on purpose: pkg/config's Loader and quicbaasd's own viper
// decode share it, and the seed configuration row (docs/SPEC.md, seed) asks
// for no public decoding API. It takes the two fields rather than the config
// type, so pkg/config can use it without an import cycle.
package bootstrapdecode

import (
	"github.com/spf13/viper"
)

// Keys of the bootstrap block whose presence Decode keeps.
const (
	SeedKey      = "bootstrap.seed"
	SeedTrustKey = "bootstrap.seed_trust"
)

// Decode unmarshals every source v holds into out, then marks a
// bootstrap.seed or bootstrap.seed_trust key that is present but null (a
// bare `seed:`, as a template renders an empty value) as an empty value in
// seed or trust. The decoder leaves a null value as an absent key, which
// would read as "no seed" or "no pin"; an empty value is refused by the
// bootstrap guard. `seed: ""` already decodes to a non-nil empty value.
func Decode(v *viper.Viper, out any, seed, trust **string) error {
	if err := v.Unmarshal(out); err != nil {
		return err
	}
	block, ok := v.Get("bootstrap").(map[string]any)
	if !ok {
		return nil
	}
	for key, field := range map[string]**string{
		"seed":       seed,
		"seed_trust": trust,
	} {
		if _, present := block[key]; present && *field == nil {
			empty := ""
			*field = &empty
		}
	}
	return nil
}
