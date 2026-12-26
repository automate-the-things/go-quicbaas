// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package main

import (
	"bytes"
	"encoding/json"
	"io"

	"gopkg.in/yaml.v3"
)

// writeSecretsYAML writes the YAML form of the JSON output of v, with the same
// keys and values. It goes through JSON because encoding the structs directly
// would give other keys (yaml.v3 does not read json tags) and would print bytes
// as lists of integers instead of base64 strings.
func writeSecretsYAML(w io.Writer, v interface{}) error {
	encoded, err := json.Marshal(v)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var tree interface{}
	if err := decoder.Decode(&tree); err != nil {
		return err
	}

	encoder := yaml.NewEncoder(w)
	if err := encoder.Encode(yamlNumbers(tree)); err != nil {
		return err
	}
	return encoder.Close()
}

// yamlNumbers replaces every json.Number in a decoded JSON tree by a plain YAML
// scalar, so a number keeps its digits and is not written as a string.
func yamlNumbers(v interface{}) interface{} {
	switch t := v.(type) {
	case json.Number:
		return &yaml.Node{Kind: yaml.ScalarNode, Value: t.String()}
	case map[string]interface{}:
		for k, e := range t {
			t[k] = yamlNumbers(e)
		}
	case []interface{}:
		for i, e := range t {
			t[i] = yamlNumbers(e)
		}
	}
	return v
}
