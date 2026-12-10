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

package quicbaas

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestKMSBackendAVR_IsTheDeviceBackend proves the SDK's avr name is go-xkms's
// trusted-firmware device backend, the one pkg/server composes.
func TestKMSBackendAVR_IsTheDeviceBackend(t *testing.T) {
	if KMSBackendAVR != config.BackendTypeAVR || string(KMSBackendAVR) != "avr" {
		t.Fatalf("KMSBackendAVR = %q, want config.BackendTypeAVR (%q)", KMSBackendAVR, config.BackendTypeAVR)
	}
}

// TestKMSConfig_AVRThroughSDK proves an embedding application configures the
// device backend with the SDK's names alone: an avr KMS configuration with a
// serial port validates, and one without it is refused with a typed error on
// kms.avr.device.
func TestKMSConfig_AVRThroughSDK(t *testing.T) {
	c := DefaultKMSConfig()
	c.Enabled = true
	c.Backend = KMSBackendAVR
	c.AVR = KMSAVRConfig{Device: "/dev/ttyUSB0"}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate() with a device = %v, want nil", err)
	}

	c.AVR = KMSAVRConfig{}
	err := c.Validate()
	var ve *config.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("Validate() without a device = %v, want *config.ValidationError", err)
	}
	if ve.Field != "kms.avr.device" {
		t.Fatalf("ValidationError.Field = %q, want kms.avr.device", ve.Field)
	}
}
