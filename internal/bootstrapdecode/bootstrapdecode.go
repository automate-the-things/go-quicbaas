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

// Package bootstrapdecode reads and decodes a node configuration from viper
// while keeping the presence of the bootstrap block's bootstrap.seed and
// bootstrap.seed_trust keys, which viper's decoder alone reads as absent when
// they are bare (null).
//
// It is internal on purpose: pkg/config's Loader and quicbaasd's own viper
// decode share it, and the seed configuration row (docs/SPEC.md, seed) asks
// for no public decoding API. It takes the two fields rather than the config
// type, so pkg/config can use it without an import cycle.
package bootstrapdecode

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/viper"
)

// Keys of the bootstrap block whose presence ReadInConfig keeps.
const (
	SeedKey      = "bootstrap.seed"
	SeedTrustKey = "bootstrap.seed_trust"
)

// readFile reads the configuration file's snapshot; a test replaces it to
// stand for a file swapped after viper's own read.
var readFile = func(path string) ([]byte, error) {
	return os.ReadFile(path) // #nosec G304 -- the file viper just read
}

// ReadInConfig reads v's configuration file as viper's own ReadInConfig
// does (the explicit file or the one its search finds, with the same
// errors), then replaces v's file layer with one snapshot of that file in
// which a bootstrap.seed or bootstrap.seed_trust key named with a null value
// (a bare `seed:`, as a template renders an empty value) holds an empty
// string instead.
//
// Viper's decoder reads a null as an absent key and falls through it to a
// lower source: a default would then mask the blank the operator wrote, and
// an absent key would read as "no seed" or "no pin", which the bootstrap
// guard cannot refuse. An empty string in the file layer is refused as
// blank, and outranks only what the file outranks: an override (Set), a
// changed flag and the environment still win over it, as viper resolves
// them.
//
// The key presence and the values come from the same bytes: the file is
// read once more after viper's read, and both the layer v decodes and the
// null scan are built from that one read, so a file replaced between the
// two reads cannot leave a null of one version beside the values of the
// other. Both key forms are scanned: the nested bootstrap block and a
// literal top-level `bootstrap.seed` key, which viper also accepts.
func ReadInConfig(v *viper.Viper) error {
	if err := v.ReadInConfig(); err != nil {
		return err
	}
	path := v.ConfigFileUsed()
	data, err := readFile(path)
	if err != nil {
		return err
	}
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return err
	}
	nulls, err := fileNulls(path, data)
	if err != nil {
		return err
	}
	if len(nulls) == 0 {
		return nil
	}
	block := make(map[string]any, len(nulls))
	for _, key := range nulls {
		block[strings.TrimPrefix(key, "bootstrap.")] = ""
	}
	return v.MergeConfigMap(map[string]any{"bootstrap": block})
}

// Decode unmarshals every source v holds into out, then settles the
// bootstrap.seed and bootstrap.seed_trust keys in seed and trust: a key
// Unmarshal did not enumerate (one only the environment sets, which viper
// lists for no other source) is resolved by lookup, through viper's own
// precedence, and a key no source sets stays nil. `seed: ""` already
// decodes to a non-nil empty value, and a bare key keeps its presence when
// the file was read through ReadInConfig.
//
// A key is never present only because it is registered: viper lists a key
// bound with BindEnv whether or not its variable is set, so an unset
// binding, which an embedding host may add through Loader.GetViper, leaves
// the key nil. An empty variable is no value, as viper reads it.
//
// A configuration v holds from a reader (ReadConfig) or a file read by
// viper's own ReadInConfig keeps no null.
func Decode(v *viper.Viper, out any, seed, trust **string) error {
	if err := v.Unmarshal(out); err != nil {
		return err
	}
	for key, field := range map[string]**string{
		SeedKey:      seed,
		SeedTrustKey: trust,
	} {
		if *field == nil && v.IsSet(key) {
			value := v.GetString(key)
			*field = &value
		}
	}
	return nil
}

// fileNulls returns the bootstrap keys the configuration data names with a
// null value, in either key form. data is parsed as the file at path is: by
// its extension, or as YAML when the extension is not one viper reads.
func fileNulls(path string, data []byte) ([]string, error) {
	file := viper.New()
	ext := strings.TrimPrefix(filepath.Ext(path), ".")
	if !slices.Contains(viper.SupportedExts, ext) {
		ext = "yaml"
	}
	file.SetConfigType(ext)
	if err := file.ReadConfig(bytes.NewReader(data)); err != nil {
		return nil, err
	}
	var nulls []string
	keys := file.AllKeys()
	for _, key := range []string{SeedKey, SeedTrustKey} {
		if slices.Contains(keys, key) && file.Get(key) == nil {
			nulls = append(nulls, key)
		}
	}
	return nulls, nil
}
