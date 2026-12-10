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

package sdlc

import "strconv"

// DefaultMergeTrainMaxSize is the size a binding's retired merge_train
// setting reports when it names none.
const DefaultMergeTrainMaxSize = 5

// MaxMergeTrainSize bounds what a binding may configure.
const MaxMergeTrainSize = 25

// MergeTrainPolicy is the binding's merge_train setting. RETIRED: merge
// trains are gone (SF-TR-01): an epic's verified lanes land on the epic's
// one pull request from its issue branch, and no train branch exists. Nothing
// reads the setting; it stays on the binding, still validated, only so the
// API that carries it keeps its shape until its field is removed (plan #2362,
// slice S4b).
type MergeTrainPolicy struct {
	// Disabled is the retired switch; nothing reads it.
	Disabled bool `json:"disabled,omitempty"`

	// MaxSize is the retired bound; nothing reads it.
	MaxSize int `json:"max_size,omitempty"`
}

// Size is the configured bound or the default.
func (p MergeTrainPolicy) Size() int {
	if p.MaxSize <= 0 {
		return DefaultMergeTrainMaxSize
	}
	return p.MaxSize
}

// Validate refuses a bound outside 0..MaxMergeTrainSize.
func (p MergeTrainPolicy) Validate() error {
	if p.MaxSize < 0 || p.MaxSize > MaxMergeTrainSize {
		return &InvalidInputError{
			Field:   "merge_train.max_size",
			Message: "must be between 1 and " + strconv.Itoa(MaxMergeTrainSize) + ", or zero for the default",
		}
	}
	return nil
}
