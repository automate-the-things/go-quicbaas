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

package pluginadmission

import (
	"fmt"
	"slices"

	"github.com/jeremyhahn/go-quicbaas/pkg/processunit"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// Isolation is the isolation class a package's units run in. There is no
// class for a bare process: a plugin never runs as one.
type Isolation string

// The isolation classes, weakest first.
const (
	IsolationContainer      Isolation = "container"
	IsolationVM             Isolation = "vm"
	IsolationConfidentialVM Isolation = "confidential-vm"
)

// isolationRank orders the isolation classes; an unknown class is -1.
func isolationRank(i Isolation) int {
	return slices.Index([]Isolation{IsolationContainer, IsolationVM, IsolationConfidentialVM}, i)
}

// Unit is what the template of one of a package's units states about how it
// runs. A field left empty is the template's default: a container on the node.
type Unit struct {
	Class          processunit.Class
	IsolationClass serviceplane.IsolationClass
}

// UnitTemplate answers the weakest unit template that gives the class i, and
// false for a class that is not one. A unit template names no plain VM, so a
// package that states vm needs units that run in a confidential VM.
func (i Isolation) UnitTemplate() (Unit, bool) {
	switch i {
	case IsolationContainer:
		return Unit{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationNode}, true
	case IsolationVM, IsolationConfidentialVM:
		return Unit{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationConfidentialVM}, true
	}
	return Unit{}, false
}

// defaultFloors are the built-in floors per publisher class. A document
// raises them; rules.floor adds the one that also depends on the package.
func defaultFloors() map[Class]Isolation {
	return map[Class]Isolation{
		ClassOurs: IsolationContainer, ClassVerified: IsolationContainer, ClassOutside: IsolationContainer,
	}
}

// floor is the weakest class the package may run in: the floor of its
// publisher class, and confidential-vm for a system plugin on shared nodes
// that is not ours. A verified publisher is an outside one whose identity is
// proven, so it is held to the same floor. No document lifts it.
func (r rules) floor(class Class, f Facts) Isolation {
	if class != ClassOurs && f.Scope == ScopeSystem && !f.DedicatedNodes {
		return IsolationConfidentialVM
	}
	return r.floors[class]
}

// refuseIsolation answers why the package's isolation is not enough, or ""
// when it is: the class it states meets the floor, and every one of its units
// is a container whose template gives at least that class.
func (r rules) refuseIsolation(class Class, f Facts) string {
	floor := r.floor(class, f)
	want, ok := f.Isolation.UnitTemplate()
	if !ok || isolationRank(f.Isolation) < isolationRank(floor) {
		return fmt.Sprintf("isolation: %q is below the floor %s of publisher class %s", f.Isolation, floor, class)
	}
	if len(f.Units) == 0 {
		return "isolation: the package states no unit"
	}
	for i, u := range f.Units {
		if have, err := processunit.ParseClass(string(u.Class)); err != nil || have != want.Class {
			return fmt.Sprintf("isolation: unit %d is of class %q, a plugin's unit is a container", i, u.Class)
		}
		have, err := serviceplane.ResolveIsolationClass(u.IsolationClass)
		if err != nil || have != want.IsolationClass && want.IsolationClass != serviceplane.IsolationNode {
			return fmt.Sprintf("isolation: unit %d of isolation class %q does not give %s", i, u.IsolationClass, f.Isolation)
		}
	}
	return ""
}
