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
	"reflect"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// Keys of the bootstrap block whose presence the decoder keeps.
const (
	SeedKey      = "bootstrap.seed"
	SeedTrustKey = "bootstrap.seed_trust"
)

// Option returns the viper option that keeps the presence of a bare
// bootstrap.seed or bootstrap.seed_trust key: every configuration the viper
// decodes (ReadInConfig, ReadConfig, MergeConfig) holds an empty string, not
// a null, for such a key (a bare `seed:`, as a template renders an empty
// value), in either key form: the nested bootstrap block and a literal
// top-level `bootstrap.seed` key, which viper also accepts.
//
// Viper's decoder reads a null as an absent key and falls through it to a
// lower source: a default would then mask the blank the operator wrote, and
// an absent key would read as "no seed" or "no pin", which the bootstrap
// guard cannot refuse. An empty string in the file layer is refused as
// blank, and outranks only what the file outranks: an override (Set), a
// changed flag and the environment still win over it, as viper resolves
// them.
//
// The blanking is done inside viper's own decode: the bytes viper read once,
// through its own filesystem (SetFs) or reader, parsed by the decoder of the
// format viper selected (SetConfigType, else the file's extension). No second
// read of the file and no second parse can disagree with the values.
//
// The option replaces the viper's decoder registry with viper's default
// codecs, each wrapped.
func Option() viper.Option {
	return observedOption(nil)
}

// New returns a viper built with Option.
func New() *viper.Viper {
	return viper.NewWithOptions(Option())
}

// NewObserved returns a viper built like New whose decoder hands observe
// every map it decodes a configuration into, once the bare keys are blanked.
// A ReadInConfig or ReadConfig installs that very map as the viper's file
// layer, so a caller that reads a file learns the map holding its settings
// (pkg/config's Loader keeps the file it read apart from what a host puts in
// the layer). MergeConfig decodes into a map it then merges; MergeConfigMap
// decodes nothing.
func NewObserved(observe func(map[string]any)) *viper.Viper {
	return viper.NewWithOptions(observedOption(observe))
}

// observedOption is Option with an observer of the decoded maps, nil for none.
func observedOption(observe func(map[string]any)) viper.Option {
	return viper.WithDecoderRegistry(registry{codecs: viper.NewCodecRegistry(), observe: observe})
}

// registry returns viper's default decoder for a format, wrapped so that a
// bare bootstrap key decodes to an empty string.
type registry struct {
	codecs  *viper.DefaultCodecRegistry
	observe func(map[string]any)
}

// Decoder implements viper.DecoderRegistry.
func (r registry) Decoder(format string) (viper.Decoder, error) {
	d, err := r.codecs.Decoder(format)
	if err != nil {
		return nil, err
	}
	return keepBare{Decoder: d, observe: r.observe}, nil
}

// keepBare decodes with the format's decoder, then blanks the bare bootstrap
// keys of the result.
type keepBare struct {
	viper.Decoder
	observe func(map[string]any)
}

// Decode implements viper.Decoder.
func (d keepBare) Decode(b []byte, m map[string]any) error {
	if err := d.Decoder.Decode(b, m); err != nil {
		return err
	}
	BlankNulls(m)
	if d.observe != nil {
		d.observe(m)
	}
	return nil
}

// IsFileLayer reports whether m is v's file layer, the map v's last
// ReadInConfig or ReadConfig installed (and MergeConfig and MergeConfigMap
// merge into): false once a later read replaced it.
//
// Viper publishes no accessor for the layer, so its unexported config field
// is compared by address through reflect, read only; the package's tests
// fail if a viper release renames it.
func IsFileLayer(v *viper.Viper, m map[string]any) bool {
	layer := fileLayer(v)
	return m != nil && layer.IsValid() && layer.Pointer() == reflect.ValueOf(m).Pointer()
}

// fileLayer returns v's file layer, a read-only reflect value of map kind,
// or the zero Value when viper holds none or no longer names it config.
func fileLayer(v *viper.Viper) reflect.Value {
	layer := reflect.ValueOf(v).Elem().FieldByName("config")
	if !layer.IsValid() || layer.Kind() != reflect.Map || layer.IsNil() {
		return reflect.Value{}
	}
	return layer
}

// BlankNulls sets every bootstrap.seed or bootstrap.seed_trust key of the
// decoded map m that holds a null to an empty string, in either key form.
// Keys are matched without regard to case, as viper matches them.
func BlankNulls(m map[string]any) {
	for key, value := range m {
		if value == nil && (strings.EqualFold(key, SeedKey) || strings.EqualFold(key, SeedTrustKey)) {
			m[key] = ""
			continue
		}
		block, ok := value.(map[string]any)
		if !ok || !strings.EqualFold(key, "bootstrap") {
			continue
		}
		for leaf, v := range block {
			if v == nil && (strings.EqualFold(leaf, "seed") || strings.EqualFold(leaf, "seed_trust")) {
				block[leaf] = ""
			}
		}
	}
}

// boolWordsHook reads the words yes and on as true and no and off as false,
// in any case, when a string decodes into a boolean. Any other value is
// returned unchanged for the decoder to parse, so a malformed boolean such
// as "maybe" is still refused.
func boolWordsHook(from, to reflect.Kind, data any) (any, error) {
	if from != reflect.String || to != reflect.Bool {
		return data, nil
	}
	switch strings.ToLower(reflect.ValueOf(data).String()) {
	case "yes", "on":
		return true, nil
	case "no", "off":
		return false, nil
	}
	return data, nil
}

// Decode unmarshals every source v holds into out, then settles the
// bootstrap.seed and bootstrap.seed_trust keys in seed and trust: a key
// Unmarshal did not enumerate (one only the environment sets, which viper
// lists for no other source) is resolved by lookup, through viper's own
// precedence, and a key no source sets stays nil. `seed: ""` already
// decodes to a non-nil empty value, and a bare key keeps its presence when
// the viper was built with Option.
//
// A key is never present only because it is registered: viper lists a key
// bound with BindEnv whether or not its variable is set, so an unset
// binding, which an embedding host may add through Loader.GetViper, leaves
// the key nil. An empty variable is no value, as viper reads it.
//
// A configuration a viper built without Option decodes keeps no null.
//
// A boolean key also accepts yes, on, no and off, in any case (see
// boolWordsHook), as well as what viper reads as a boolean: an environment
// variable such as QUICBAAS_OBJECT_STORAGE_ENABLED=yes enables the key, and
// a quoted config file value "yes" or "off" is now accepted too.
func Decode(v *viper.Viper, out any, seed, trust **string) error {
	if err := v.Unmarshal(out, func(c *mapstructure.DecoderConfig) {
		c.DecodeHook = mapstructure.ComposeDecodeHookFunc(boolWordsHook, c.DecodeHook)
	}); err != nil {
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
