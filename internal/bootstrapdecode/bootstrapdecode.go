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
	"unsafe"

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
	return viper.WithDecoderRegistry(registry{codecs: viper.NewCodecRegistry()})
}

// New returns a viper built with Option.
func New() *viper.Viper {
	return viper.NewWithOptions(Option())
}

// registry returns viper's default decoder for a format, wrapped so that a
// bare bootstrap key decodes to an empty string.
type registry struct {
	codecs *viper.DefaultCodecRegistry
}

// Decoder implements viper.DecoderRegistry.
func (r registry) Decoder(format string) (viper.Decoder, error) {
	d, err := r.codecs.Decoder(format)
	if err != nil {
		return nil, err
	}
	return keepBare{Decoder: d}, nil
}

// keepBare decodes with the format's decoder, then blanks the bare bootstrap
// keys of the result.
type keepBare struct {
	viper.Decoder
}

// Decode implements viper.Decoder.
func (d keepBare) Decode(b []byte, m map[string]any) error {
	if err := d.Decoder.Decode(b, m); err != nil {
		return err
	}
	BlankNulls(m)
	return nil
}

// ConfigLayer returns v's config-file layer: the map v's last ReadInConfig or
// ReadConfig installed, or a MergeConfigMap into a viper with none created,
// and into which MergeConfig and MergeConfigMap merge. It is nil when v holds
// none. The map is v's own, not a copy: a change to it is a change to v.
//
// Viper publishes no accessor for its layers, so ConfigLayer, OverrideLayer
// and SetConfigLayer reach the unexported fields config and override by name;
// the package's tests fail if a viper release renames or retypes them, and
// until then ConfigLayer and OverrideLayer return nil and SetConfigLayer does
// nothing.
func ConfigLayer(v *viper.Viper) map[string]any {
	return layerOf(v, "config")
}

// OverrideLayer returns v's override layer, the nested map Set writes into,
// or nil when v holds none. The map is v's own, not a copy.
func OverrideLayer(v *viper.Viper) map[string]any {
	return layerOf(v, "override")
}

// SetConfigLayer installs m as v's config-file layer, as a ReadConfig of m's
// settings would; nil leaves v with none.
func SetConfigLayer(v *viper.Viper, m map[string]any) {
	if field := layerField(v, "config"); field.IsValid() {
		field.Set(reflect.ValueOf(m))
	}
}

// layerOf returns the map in v's layer field name, or nil.
func layerOf(v *viper.Viper, name string) map[string]any {
	field := layerField(v, name)
	if !field.IsValid() {
		return nil
	}
	return field.Interface().(map[string]any)
}

// layerField returns v's unexported field name as a settable value of type
// map[string]any, or the zero Value when viper has no such field.
func layerField(v *viper.Viper, name string) reflect.Value {
	field := reflect.ValueOf(v).Elem().FieldByName(name)
	if !field.IsValid() || field.Type() != reflect.TypeOf(map[string]any(nil)) {
		return reflect.Value{}
	}
	return reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem()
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
