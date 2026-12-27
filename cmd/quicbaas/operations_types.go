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

// Package main provides local type definitions for operations that were
// previously in the deleted pkg/operations package. These types are used
// by CLI commands for display and configuration purposes.
package main

import "time"

// RebalanceReport contains the result of a rebalance operation.
type RebalanceReport struct {
	StartTime       time.Time     `json:"start_time"`
	EndTime         time.Time     `json:"end_time"`
	Duration        time.Duration `json:"duration"`
	MovesCompleted  int           `json:"moves_completed"`
	MovesFailed     int           `json:"moves_failed"`
	KeysRebalanced  int64         `json:"keys_rebalanced"`
	BytesRebalanced int64         `json:"bytes_rebalanced"`
	ImbalanceBefore float64       `json:"imbalance_before"`
	ImbalanceAfter  float64       `json:"imbalance_after"`
	Errors          []string      `json:"errors,omitempty"`
}
