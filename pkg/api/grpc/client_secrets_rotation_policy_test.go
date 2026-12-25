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

package grpc

import (
	stderrors "errors"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// clientSecretRotationPolicy refuses, as the caller's InvalidInput, a policy
// the whole-second, int32 wire cannot carry unchanged (go-quicbaas#3439).
func TestClientSecretRotationPolicy_RefusesUnrepresentable(t *testing.T) {
	cases := map[string]*service.SecretRotationPolicy{
		"fractional interval": {Interval: 1500 * time.Millisecond},
		"negative interval":   {Interval: -time.Second},
		"negative retain":     {Interval: time.Hour, RetainVersions: -1},
	}
	if strconv.IntSize == 64 {
		cases["retain above int32"] = &service.SecretRotationPolicy{Interval: time.Hour, RetainVersions: math.MaxInt32 + 1}
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := clientSecretRotationPolicy(p)
			var qb *errors.QBError
			if !stderrors.As(err, &qb) || qb.Code != errors.ErrInvalidInput {
				t.Fatalf("clientSecretRotationPolicy(%+v) = %v, want InvalidInput", p, err)
			}
		})
	}

	got, err := clientSecretRotationPolicy(&service.SecretRotationPolicy{Interval: 90 * time.Second, RetainVersions: 4, RotationLambda: "fn"})
	if err != nil {
		t.Fatalf("whole-second policy: %v", err)
	}
	if got.GetIntervalSeconds() != 90 || got.GetRetainVersions() != 4 || got.GetRotationLambda() != "fn" {
		t.Errorf("wire policy = %+v", got)
	}
	if got.GetNextRotation() != 0 {
		t.Errorf("unscheduled policy NextRotation = %d, want 0", got.GetNextRotation())
	}

	next := time.Unix(1_900_000_000, 0)
	scheduled, err := clientSecretRotationPolicy(&service.SecretRotationPolicy{Interval: time.Hour, NextRotation: next})
	if err != nil {
		t.Fatalf("scheduled policy: %v", err)
	}
	if scheduled.GetNextRotation() != next.Unix() {
		t.Errorf("scheduled policy NextRotation = %d, want %d", scheduled.GetNextRotation(), next.Unix())
	}
}
