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

package credentials

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The stored record of a material keeper keeps the material ID only, and
// nothing when the data names none: no secret value is ever kept.
func TestDurableData_KeepsTheMaterialIDOnly(t *testing.T) {
	require.Nil(t, DurableData(nil))
	require.Nil(t, DurableData(map[string]string{"value": "secret"}))
	require.Nil(t, DurableData(map[string]string{MaterialIDKey: "", "value": "secret"}))
	require.Equal(t,
		map[string]string{MaterialIDKey: "m-1"},
		DurableData(map[string]string{MaterialIDKey: "m-1", "value": "secret"}))
}

// A caller is given every entry but the material ID, and the data itself is
// not changed.
func TestPublicData_DropsTheMaterialID(t *testing.T) {
	plain := map[string]string{"value": "secret"}
	require.Equal(t, plain, PublicData(plain))

	data := map[string]string{MaterialIDKey: "m-1", "value": "secret", "name": "n"}
	got := PublicData(data)
	require.Equal(t, map[string]string{"value": "secret", "name": "n"}, got)
	require.Equal(t, "m-1", data[MaterialIDKey], "the caller's data was changed")
	require.Len(t, data, 3)
}
