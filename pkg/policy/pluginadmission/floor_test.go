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
	"encoding/json"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/processunit"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// floorCase is one package of each publisher class and a document that admits
// all three, so that only the isolation decides.
type floorCase struct {
	e     Evaluator
	roots []string
	facts map[Class]Facts
}

func newFloorCase(t *testing.T) floorCase {
	t.Helper()
	ours, root := newKey(t), newCert(t, "root", true)
	outside := ourFacts(newKey(t))
	outside.Certificate, outside.Root = newCert(t, "publisher", false), root
	verified := outside
	verified.Verified = true
	return floorCase{
		e:     anchored(ours),
		roots: []string{string(pemOf("CERTIFICATE", root))},
		facts: map[Class]Facts{ClassOurs: ourFacts(ours), ClassVerified: verified, ClassOutside: outside},
	}
}

// spec is a document that admits every class, with the given floors.
func (c floorCase) spec(t *testing.T, floors map[Class]Isolation) json.RawMessage {
	t.Helper()
	return specJSON(t, Spec{
		Publishers: &Publishers{Classes: []Class{ClassOurs, ClassVerified, ClassOutside}, Roots: c.roots},
		Isolation:  floors,
	})
}

// runsAs puts the package and its one unit in the isolation class i.
func runsAs(f Facts, i Isolation) Facts {
	f.Isolation = i
	f.Units = []Unit{{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationConfidentialVM}}
	if i == IsolationContainer {
		f.Units[0].IsolationClass = serviceplane.IsolationNode
	}
	return f
}

// TestFloor_ContainerForEveryPublisher: a container unit of isolation class
// node is enough for a tenant's plugin of any publisher, and nothing less is.
func TestFloor_ContainerForEveryPublisher(t *testing.T) {
	c := newFloorCase(t)
	raw := c.spec(t, nil)
	want := Unit{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationNode}
	if u, ok := IsolationContainer.UnitTemplate(); !ok || u != want {
		t.Errorf("container asks for %+v, %v, want %+v", u, ok, want)
	}
	for class, f := range c.facts {
		t.Run(string(class), func(t *testing.T) {
			for _, i := range []Isolation{IsolationContainer, IsolationVM, IsolationConfidentialVM} {
				if d := evaluate(t, c.e, raw, runsAs(f, i)); !d.Allow {
					t.Errorf("%s: decision = %+v, want allowed", i, d)
				}
			}
			// The template's own defaults are a container on the node.
			f.Units = []Unit{{}}
			if d := evaluate(t, c.e, raw, f); !d.Allow {
				t.Errorf("a template with its defaults: decision = %+v, want allowed", d)
			}
			for _, i := range []Isolation{"", "node", "process", "Container"} {
				f.Isolation = i
				wantDenied(t, evaluate(t, c.e, raw, f), "isolation")
			}
		})
	}
}

// TestFloor_ConfidentialVMForAnOutsideSystemPluginOnSharedNodes: a system
// plugin of a publisher that is not us, verified or not, needs a confidential
// VM unless its nodes are stated to be dedicated; ours does not.
func TestFloor_ConfidentialVMForAnOutsideSystemPluginOnSharedNodes(t *testing.T) {
	c := newFloorCase(t)
	raw := c.spec(t, nil)
	for _, class := range []Class{ClassVerified, ClassOutside} {
		t.Run(string(class), func(t *testing.T) {
			f := c.facts[class]
			f.Scope = ScopeSystem
			for _, i := range []Isolation{IsolationContainer, IsolationVM} {
				wantDenied(t, evaluate(t, c.e, raw, runsAs(f, i)), "isolation")
			}
			if d := evaluate(t, c.e, raw, runsAs(f, IsolationConfidentialVM)); !d.Allow {
				t.Errorf("a confidential VM on shared nodes: decision = %+v, want allowed", d)
			}
			f.DedicatedNodes = true
			if d := evaluate(t, c.e, raw, runsAs(f, IsolationContainer)); !d.Allow {
				t.Errorf("a container on dedicated nodes: decision = %+v, want allowed", d)
			}
		})
	}
	ours := c.facts[ClassOurs]
	ours.Scope = ScopeSystem
	if d := evaluate(t, c.e, raw, runsAs(ours, IsolationContainer)); !d.Allow {
		t.Errorf("our system plugin in a container: decision = %+v, want allowed", d)
	}
}

// TestFloor_PolicyRaises: a document raises the floor of the class it names
// and of no other, on dedicated nodes too.
func TestFloor_PolicyRaises(t *testing.T) {
	c := newFloorCase(t)
	order := []Isolation{IsolationContainer, IsolationVM, IsolationConfidentialVM}
	for raised := range c.facts {
		for at, floor := range order {
			raw := c.spec(t, map[Class]Isolation{raised: floor})
			for class, f := range c.facts {
				f.DedicatedNodes = true
				for have, i := range order {
					d := evaluate(t, c.e, raw, runsAs(f, i))
					if want := class != raised || have >= at; d.Allow != want {
						t.Errorf("floor %s for %s: a package of %s in %s: decision = %+v, want allow %v", floor, raised, class, i, d, want)
					}
				}
			}
		}
	}
}

// TestValidate_LoweredFloorRefused: no document lowers a floor. One that names
// less than a container is refused, and one that names a container for an
// outside publisher leaves the floor of its system plugins where it is.
func TestValidate_LoweredFloorRefused(t *testing.T) {
	c := newFloorCase(t)
	for class := range c.facts {
		for _, floor := range []Isolation{"process", "node", "none"} {
			err := c.e.Validate(c.spec(t, map[Class]Isolation{class: floor}))
			if err == nil || !strings.Contains(err.Error(), "isolation."+string(class)) {
				t.Errorf("floor %q for %s: err = %v, want a refusal naming the class", floor, class, err)
			}
		}
	}
	raw := c.spec(t, map[Class]Isolation{ClassVerified: IsolationContainer, ClassOutside: IsolationVM})
	for _, class := range []Class{ClassVerified, ClassOutside} {
		f := c.facts[class]
		f.Scope = ScopeSystem
		wantDenied(t, evaluate(t, c.e, raw, runsAs(f, IsolationVM)), "isolation")
	}
}

// TestFloor_ProcessUnitRefused: a package that states a class its units do not
// run in is refused: a bare process, whoever published it and whatever the
// package states; a unit below the stated class; and no unit at all.
func TestFloor_ProcessUnitRefused(t *testing.T) {
	c := newFloorCase(t)
	raw := c.spec(t, nil)
	node := Unit{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationNode}
	confidential := Unit{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationConfidentialVM}
	for class, f := range c.facts {
		for name, tc := range map[string]struct {
			isolation Isolation
			units     []Unit
			reason    string
		}{
			"a process":                       {IsolationContainer, []Unit{{Class: processunit.ClassProcess}}, "process"},
			"a process beside a container":    {IsolationContainer, []Unit{node, {Class: processunit.ClassProcess}}, "process"},
			"a process said to be a VM":       {IsolationConfidentialVM, []Unit{{processunit.ClassProcess, serviceplane.IsolationConfidentialVM}}, "process"},
			"an unknown unit class":           {IsolationContainer, []Unit{{Class: "daemon"}}, "daemon"},
			"an unknown isolation class":      {IsolationContainer, []Unit{{IsolationClass: "host"}}, "host"},
			"a container said to be a VM":     {IsolationVM, []Unit{node}, "isolation"},
			"a container beside a VM of ours": {IsolationConfidentialVM, []Unit{confidential, node}, "isolation"},
			"no unit":                         {IsolationContainer, nil, "no unit"},
		} {
			t.Run(string(class)+"/"+name, func(t *testing.T) {
				f.Isolation, f.Units = tc.isolation, tc.units
				d := evaluate(t, c.e, raw, f)
				wantDenied(t, d, "isolation")
				wantDenied(t, d, tc.reason)
			})
		}
		// The alias of a confidential VM is one.
		f.Isolation, f.Units = IsolationConfidentialVM, []Unit{{IsolationClass: "kata-qemu-snp"}}
		if d := evaluate(t, c.e, raw, f); !d.Allow {
			t.Errorf("%s: an alias of confidential-vm: decision = %+v, want allowed", class, d)
		}
	}
	for _, i := range []Isolation{"", "process", "node"} {
		if u, ok := i.UnitTemplate(); ok {
			t.Errorf("%q has the unit template %+v, want none", i, u)
		}
	}
}
