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
	"errors"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// TestCreateSDKServicesClient: the services client factory surfaces an SDK
// construction error, and otherwise answers the SDK's services client.
func TestCreateSDKServicesClient(t *testing.T) {
	orig := sdkClientFactory
	t.Cleanup(func() { sdkClientFactory = orig })

	errNoSDK := errors.New("no sdk")
	sdkClientFactory = func() (quicbaas.Client, error) { return nil, errNoSDK }
	if _, err := createSDKServicesClient(); !errors.Is(err, errNoSDK) {
		t.Fatalf("createSDKServicesClient = %v, want %v", err, errNoSDK)
	}

	sdkClientFactory = func() (quicbaas.Client, error) { return &mockSDKClient{}, nil }
	client, err := createSDKServicesClient()
	if err != nil {
		t.Fatalf("createSDKServicesClient: %v", err)
	}
	if client != nil {
		t.Fatal("the mock SDK client mounts no services client")
	}
}
