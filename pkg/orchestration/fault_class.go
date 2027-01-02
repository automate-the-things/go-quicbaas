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

package orchestration

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// FaultClass declares one environment fault the engine does not know itself:
// a dependency of one kind of work failed, and the work did not. The package
// that owns the dependency declares it, so the engine can refund the attempt
// without naming the dependency.
//
// A declared fault requeues, bounded like the engine's own requeueing faults.
type FaultClass struct {
	// Name is the class as tasks, jobs and logs carry it.
	Name string

	// Meaning says in one clause what the class means to somebody who was
	// not watching.
	Meaning string

	// Reason is what an attempt that ends on the fault records.
	Reason string

	// Match is the sentinel an error of this class unwraps to.
	Match error

	// NeverCharged refunds the attempt even at the bound on consecutive
	// faults (see faultsNeverCharged).
	NeverCharged bool
}

// declaredFaults are the declared classes in the order they were registered.
var declaredFaults struct {
	mu      sync.RWMutex
	classes []FaultClass
}

// RegisterFaultClass adds class to the ones the engine classifies. It is
// called from a package init function, so a stored task that carries the class
// is explained on a node whose module is switched off. A class with a missing
// part, and a name the engine already gives a fault or a job failure of its own,
// are refused.
func RegisterFaultClass(class FaultClass) error {
	for _, part := range []struct {
		name    string
		missing bool
	}{
		{"name", strings.TrimSpace(class.Name) == ""},
		{"meaning", strings.TrimSpace(class.Meaning) == ""},
		{"reason", strings.TrimSpace(class.Reason) == ""},
		{"error to match", class.Match == nil},
	} {
		if part.missing {
			return &FaultClassInvalidError{Name: class.Name, Reason: "it has no " + part.name}
		}
	}
	if engineFaultClass(class.Name) || jobFailureClasses[class.Name] {
		return &FaultClassInvalidError{Name: class.Name, Reason: "the engine has a class of that name"}
	}
	declaredFaults.mu.Lock()
	defer declaredFaults.mu.Unlock()
	if slices.ContainsFunc(declaredFaults.classes, func(c FaultClass) bool { return c.Name == class.Name }) {
		return &FaultClassInvalidError{Name: class.Name, Reason: "it is already registered"}
	}
	declaredFaults.classes = append(declaredFaults.classes, class)
	return nil
}

// DeclaredFault returns the environment fault err is, when it unwraps to the
// sentinel of a registered class.
func DeclaredFault(err error) (EnvironmentFault, bool) {
	class, ok := findDeclaredFault(func(c FaultClass) bool { return errors.Is(err, c.Match) })
	if !ok {
		return EnvironmentFault{}, false
	}
	return EnvironmentFault{Class: class.Name, Reason: class.Reason}, true
}

// isDeclaredFault reports whether err is a fault of a registered class.
func isDeclaredFault(err error) bool {
	_, ok := DeclaredFault(err)
	return ok
}

// declaredFaultClass returns the registered class called name.
func declaredFaultClass(name string) (FaultClass, bool) {
	return findDeclaredFault(func(c FaultClass) bool { return c.Name == name })
}

func findDeclaredFault(match func(FaultClass) bool) (FaultClass, bool) {
	declaredFaults.mu.RLock()
	defer declaredFaults.mu.RUnlock()
	if i := slices.IndexFunc(declaredFaults.classes, match); i >= 0 {
		return declaredFaults.classes[i], true
	}
	return FaultClass{}, false
}

// ErrFaultClassInvalid indicates a fault class that cannot be registered.
var ErrFaultClassInvalid = errors.New("orchestration: the fault class cannot be registered")

// FaultClassInvalidError reports the class that was refused and why.
type FaultClassInvalidError struct {
	Name   string
	Reason string
}

// Error implements the error interface.
func (e *FaultClassInvalidError) Error() string {
	return ErrFaultClassInvalid.Error() + ": " + strconv.Quote(e.Name) + ": " + e.Reason
}

// Unwrap returns the sentinel error for errors.Is support.
func (e *FaultClassInvalidError) Unwrap() error { return ErrFaultClassInvalid }
