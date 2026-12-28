//go:build rest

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

package rest

import (
	"reflect"
	"testing"
)

// TestRESTClientHasNoPathAddressedDEKMethods holds the REST client to the
// retirement of the path-addressed DEK surface (row #1653, R4, slice 7 step
// 1c): no exported Go method of RESTClient calls the /api/v1/kms/deks routes.
// go-qrdb's tenant keyring, reached through the SDK's Security().TenantDEK(),
// serves DEKs in their place.
func TestRESTClientHasNoPathAddressedDEKMethods(t *testing.T) {
	retired := []string{
		"KMSCreateDEK",
		"KMSGetDEK",
		"KMSListDEKs",
		"KMSRotateDEK",
		"KMSDeleteDEK",
		"KMSGetDEKStatus",
		"KMSSetDefaultDEK",
		"KMSSetDEKSafety",
		"KMSClearDEKSafety",
	}
	clientType := reflect.TypeOf(&RESTClient{})
	for _, name := range retired {
		if _, ok := clientType.MethodByName(name); ok {
			t.Errorf("RESTClient.%s is still exported; the path-addressed DEK routes it calls are retired", name)
		}
	}
}
