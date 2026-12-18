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
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/viper"
)

// Keys of the bootstrap block whose presence Decode keeps.
const (
	SeedKey      = "bootstrap.seed"
	SeedTrustKey = "bootstrap.seed_trust"
)

// Decode unmarshals every source v holds into out, then settles the
// bootstrap.seed and bootstrap.seed_trust keys in seed and trust, each on its
// own, in this order:
//
//   - a value in the environment (QUICBAAS_BOOTSTRAP_SEED,
//     QUICBAAS_BOOTSTRAP_SEED_TRUST, named from the prefix set up on v) is
//     used, as the environment outranks the configuration file;
//   - a key the configuration file names with a null value (a bare `seed:`,
//     as a template renders an empty value) is an empty value, which the
//     bootstrap guard refuses. Viper's decoder reads a null as an absent key
//     and falls through it to a lower source: a default would then mask the
//     blank the operator wrote, and an absent key would read as "no seed" or
//     "no pin". A file null is settled before any default, and before a Set
//     override of the same key too, as viper publishes no way to tell an
//     override from a default: that case is refused as blank;
//   - otherwise the value any source resolves is used, and a key no source
//     sets stays nil. `seed: ""` already decodes to a non-nil empty value.
//
// A key is never present only because it is registered: viper lists a key
// bound with BindEnv whether or not its variable is set, so an unset
// binding, which an embedding host may add through Loader.GetViper, leaves
// the key nil.
//
// The file's nulls are read from the file v last read (ConfigFileUsed), the
// one layer viper does not let a caller inspect apart from the others; a
// configuration v holds from a reader (ReadConfig) has no file to read and
// no null of it is kept.
func Decode(v *viper.Viper, out any, seed, trust **string) error {
	nulls, err := fileNulls(v)
	if err != nil {
		return err
	}
	if err := v.Unmarshal(out); err != nil {
		return err
	}
	for key, field := range map[string]**string{
		SeedKey:      seed,
		SeedTrustKey: trust,
	} {
		if value, ok := envValue(v, key); ok {
			*field = &value
			continue
		}
		if nulls[key] {
			empty := ""
			*field = &empty
			continue
		}
		// A value Unmarshal did not enumerate (bound under another name) is
		// resolved by lookup.
		if *field == nil && v.IsSet(key) {
			value := v.GetString(key)
			*field = &value
		}
	}
	return nil
}

// envValue returns the non-empty value of key's environment variable, named
// from v's prefix with the key's dots as underscores, as the Loader and
// quicbaasd set it up. An empty variable is no value, as viper reads it.
func envValue(v *viper.Viper, key string) (string, bool) {
	name := strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
	if prefix := v.GetEnvPrefix(); prefix != "" {
		name = strings.ToUpper(prefix) + "_" + name
	}
	value, ok := os.LookupEnv(name)
	return value, ok && value != ""
}

// fileNulls returns the bootstrap keys the file layer of v names with a null
// value. It reads nothing when v holds no file layer with a bootstrap block,
// so a file layer cleared after a read (the Loader's missing-file path)
// carries no null of the file read before.
func fileNulls(v *viper.Viper) (map[string]bool, error) {
	path := v.ConfigFileUsed()
	if path == "" || !v.InConfig("bootstrap") {
		return nil, nil
	}
	file := viper.New()
	file.SetConfigFile(path)
	if ext := strings.TrimPrefix(filepath.Ext(path), "."); !slices.Contains(viper.SupportedExts, ext) {
		file.SetConfigType("yaml")
	}
	if err := file.ReadInConfig(); err != nil {
		return nil, err
	}
	nulls := make(map[string]bool, 2)
	for _, key := range file.AllKeys() {
		if (key == SeedKey || key == SeedTrustKey) && file.Get(key) == nil {
			nulls[key] = true
		}
	}
	return nulls, nil
}
