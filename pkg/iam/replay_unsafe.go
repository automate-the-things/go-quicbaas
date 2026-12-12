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

package iam

// ReplayUnsafe marks an error from an operation that committed, or
// compensated, state a same-request replay would collide with: a record left
// behind by a failed rollback, or an ID the rollback retired. Such an error
// is terminal even when a leader loss caused it, since retrying the request
// cannot succeed.
type ReplayUnsafe interface {
	ReplayUnsafe() bool
}

// IsReplayUnsafe reports whether err's tree (single and joined unwraps)
// holds an error marked ReplayUnsafe whose method returns true. A marker
// returning false does not hide a true marker deeper in the tree.
func IsReplayUnsafe(err error) bool {
	found := false
	walkErrorTree(err, func(e error) bool {
		if m, ok := e.(ReplayUnsafe); ok && m.ReplayUnsafe() {
			found = true
		}
		return found
	})
	return found
}

// walkErrorTree visits err and then its unwrapped children, depth first:
// the Unwrap() error child, or each Unwrap() []error child in order. visit
// returning true stops the walk.
func walkErrorTree(err error, visit func(error) bool) {
	var walk func(error) bool
	walk = func(e error) bool {
		if e == nil {
			return false
		}
		if visit(e) {
			return true
		}
		if u, ok := e.(interface{ Unwrap() error }); ok {
			return walk(u.Unwrap())
		} else if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, inner := range j.Unwrap() {
				if walk(inner) {
					return true
				}
			}
		}
		return false
	}
	walk(err)
}

// MarkReplayUnsafe marks err replay-unsafe without changing its text, for a
// failure that comes after the request consumed state a replay needs (e.g. a
// single-use session). A nil err stays nil.
func MarkReplayUnsafe(err error) error {
	if err == nil {
		return nil
	}
	return &replayUnsafeError{err: err}
}

// replayUnsafeError is the wrapper MarkReplayUnsafe returns.
type replayUnsafeError struct{ err error }

func (e *replayUnsafeError) Error() string { return e.err.Error() }

func (e *replayUnsafeError) Unwrap() error { return e.err }

func (e *replayUnsafeError) ReplayUnsafe() bool { return true }

// OperatorDetail is implemented by an error that carries detail meant for
// the operator's log and never for a public response, e.g. why a rollback
// failed.
type OperatorDetail interface {
	OperatorDetail() string
}

// OperatorDetails walks err's whole tree (single and joined unwraps) and
// returns the OperatorDetail of each error implementing it, in tree order.
func OperatorDetails(err error) []string {
	var details []string
	walkErrorTree(err, func(e error) bool {
		if d, ok := e.(OperatorDetail); ok {
			if text := d.OperatorDetail(); text != "" {
				details = append(details, text)
			}
		}
		return false
	})
	return details
}
