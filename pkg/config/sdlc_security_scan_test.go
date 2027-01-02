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

package config

import (
	"strings"
	"testing"
	"time"
)

// TestValidateSDLC_SecurityScanSweepInterval: an interval that could pass over
// a whole week is refused by name; zero and below take the default.
func TestValidateSDLC_SecurityScanSweepInterval(t *testing.T) {
	const key = "sdlc.security_scan_sweep_interval"
	cases := map[string]struct {
		interval time.Duration
		refused  bool
	}{
		"negative":       {-time.Second, false},
		"zero":           {0, false},
		"an hour":        {time.Hour, false},
		"a day":          {24 * time.Hour, false},
		"above a day":    {24*time.Hour + time.Nanosecond, true},
		"above one week": {8 * 24 * time.Hour, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := sdlcWorkerImageConfig()
			cfg.SDLC.SecurityScanSweepInterval = tc.interval
			v := NewValidator()
			v.validateSDLC(&cfg.SDLC)
			err := v.Errors()
			if !tc.refused {
				if err != nil {
					t.Fatalf("%s was refused: %v", tc.interval, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("err = %v, want a refusal of %s", err, key)
			}
		})
	}
}
