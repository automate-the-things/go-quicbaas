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
// Each key's presence is tracked on its own across every source v merges.
//
// Both keys are bound to the environment here, for every caller: a key the
// configuration file omits is read from QUICBAAS_BOOTSTRAP_SEED or
// QUICBAAS_BOOTSTRAP_SEED_TRUST through the environment set up on v (its
// prefix, key replacer and AutomaticEnv). They are resolved by lookup rather
// than with BindEnv: viper lists a bound key whether or not its variable is
// set, so a bound key would read as present.
func Decode(v *viper.Viper, out any, seed, trust **string) error {
	// Presence is read per leaf across every source viper merges (config
	// file, Set overrides, defaults, flags), before the decode drops a null
	// value. A `bootstrap` map from one source does not stand for the
	// block: an override setting only bootstrap.seed_trust shadows the
	// file's `bootstrap` map on lookup, and would hide a bare seed beside it.
	present := make(map[string]bool, 2)
	for _, key := range v.AllKeys() {
		if key == SeedKey || key == SeedTrustKey {
			present[key] = true
		}
	}
	if err := v.Unmarshal(out); err != nil {
		return err
	}
	for key, field := range map[string]**string{
		SeedKey:      seed,
		SeedTrustKey: trust,
	} {
		if *field != nil {
			continue
		}
		// An environment-only value (QUICBAAS_BOOTSTRAP_SEED,
		// QUICBAAS_BOOTSTRAP_SEED_TRUST) is resolved here: Unmarshal decodes
		// only the keys some other source names, while a lookup of the key
		// reads the environment the caller set up on v.
		if v.IsSet(key) {
			value := v.GetString(key)
			*field = &value
			continue
		}
		if present[key] {
			empty := ""
			*field = &empty
		}
	}
	return nil
}
