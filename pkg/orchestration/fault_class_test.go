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
	stderrors "errors"
	"strings"
	"testing"
)

// faultTestDependency is a class a package above the engine would declare: the
// SDLC's own declaration is tested in pkg/sdlc.
const faultTestDependency = "test_dependency_unreachable"

// faultTestDependencyKept is one whose attempt is never charged.
const faultTestDependencyKept = "test_dependency_never_charged"

var (
	errTestDependency     = stderrors.New("test: the dependency did not answer")
	errTestDependencyKept = stderrors.New("test: the other dependency did not answer")
)

func init() {
	for _, class := range []FaultClass{
		{Name: faultTestDependency, Meaning: "the test's dependency did not answer",
			Reason: "the dependency did not answer, so this attempt was not charged", Match: errTestDependency},
		{Name: faultTestDependencyKept, Meaning: "the other dependency did not answer",
			Reason: "the other dependency did not answer", Match: errTestDependencyKept, NeverCharged: true},
	} {
		if err := RegisterFaultClass(class); err != nil {
			panic(err)
		}
	}
}

// dependencyError is a stand-in for an adapter's unanswered-call error.
type dependencyError struct{ op string }

func (e *dependencyError) Error() string { return "the dependency did not answer " + e.op }
func (e *dependencyError) Unwrap() error { return errTestDependency }

// TestClassifyEnvironmentFault_ADeclaredFaultIsAnEnvironmentFault proves the
// class, the reason, and that it reaches through the wrapping a failed stage
// adds.
func TestClassifyEnvironmentFault_ADeclaredFaultIsAnEnvironmentFault(t *testing.T) {
	cases := map[string]error{
		"bare":                &dependencyError{op: "ListIssues"},
		"inside a stage":      &JobHookError{Stage: JobStageComplete, Hooks: "sdlc", JobID: "j1", Cause: &dependencyError{op: "MergePullRequest"}},
		"inside a validator":  &ValidatorExecutionError{Validator: "forge-review", Cause: &dependencyError{op: "GetPullRequest"}},
		"the sentinel itself": errTestDependency,
	}
	for name, err := range cases {
		t.Run(name, func(t *testing.T) {
			class, fault := classifyJobFailure(err)
			if class != faultTestDependency || fault.Class != faultTestDependency {
				t.Fatalf("class = %q, want %q", class, faultTestDependency)
			}
			if !strings.Contains(fault.Reason, "not charged") {
				t.Errorf("reason %q does not say the attempt was refunded", fault.Reason)
			}
		})
	}
}

// TestClassifyEnvironmentFault_AnyOtherRefusalIsTheWork proves the class
// is narrow: a dependency that ANSWERED — refused a merge, reported a moved head —
// said something about the work, and that is still charged.
func TestClassifyEnvironmentFault_AnyOtherRefusalIsTheWork(t *testing.T) {
	err := &JobHookError{Stage: JobStageComplete, Hooks: "sdlc", JobID: "j1",
		Cause: stderrors.New("sdlc: pull request head moved since it was reviewed")}
	if class, _ := classifyJobFailure(err); class != "" {
		t.Errorf("class = %q; a forge's answer was attributed to the environment", class)
	}
	if _, classified := classifyEnvironmentFault(err); classified {
		t.Error("a forge's answer was classified as an environment fault")
	}
}

// TestDeclaredFault_IsARefundedBoundedRequeue proves what the class does to
// the task: the attempt comes back and the task requeues, until the third in a
// row, which parks and is charged like every other requeueing class.
func TestDeclaredFault_IsARefundedBoundedRequeue(t *testing.T) {
	fault, _ := classifyEnvironmentFault(&dependencyError{op: "GetPullRequest"})

	first := faultOutcomeFor(&Task{}, fault)
	if !first.refund || !first.requeue || !first.counts {
		t.Errorf("first fault = %+v, want refunded, requeued and counted", first)
	}
	third := faultOutcomeFor(&Task{ConsecutiveEnvironmentFaults: MaxConsecutiveEnvironmentFaults - 1}, fault)
	if !third.bounded || third.refund {
		t.Errorf("third fault = %+v, want bounded and charged", third)
	}
	if !KnownFaultClass(faultTestDependency) {
		t.Error("the class is not known, so a park carrying it would be refused")
	}
	if _, ok := FaultClassMeaning(faultTestDependency); !ok {
		t.Error("the class has no meaning for the forge comment to quote")
	}
}

// TestDeclaredFault_WrappingALostConnectionKeepsItsClass: a dependency's error
// may carry the network failure that caused it, and must not be read as the
// fleet's.
func TestDeclaredFault_WrappingALostConnectionKeepsItsClass(t *testing.T) {
	err := stderrors.Join(&dependencyError{op: "GetPullRequest"}, ErrAgentInterrupted)
	if class, _ := classifyJobFailure(err); class != faultTestDependency {
		t.Errorf("class = %q, want %q", class, faultTestDependency)
	}
}

// TestDeclaredFault_NeverChargedIsRefundedAtTheBound proves the declaration's
// own say over the charge.
func TestDeclaredFault_NeverChargedIsRefundedAtTheBound(t *testing.T) {
	fault, ok := classifyEnvironmentFault(errTestDependencyKept)
	if !ok {
		t.Fatal("the declared fault was not classified")
	}
	third := faultOutcomeFor(&Task{ConsecutiveEnvironmentFaults: MaxConsecutiveEnvironmentFaults - 1}, fault)
	if !third.bounded || !third.refund {
		t.Errorf("third fault = %+v, want bounded and refunded", third)
	}
}

// TestFaultClassRegistry_UnknownClassRefused: a class nobody declared is not
// known, so a park carrying it is refused rather than refunded.
func TestFaultClassRegistry_UnknownClassRefused(t *testing.T) {
	const class = "nobody_declared_this"
	if KnownFaultClass(class) {
		t.Error("an undeclared class is known")
	}
	if meaning, ok := FaultClassMeaning(class); ok || meaning != "" {
		t.Errorf("an undeclared class has the meaning %q", meaning)
	}
}

// TestRegisterFaultClass_Refusals: a class that could not be explained,
// matched or told apart never enters the registry.
func TestRegisterFaultClass_Refusals(t *testing.T) {
	sentinel := stderrors.New("test: refused class")
	whole := FaultClass{Name: "test_refused_class", Meaning: "m", Reason: "r", Match: sentinel}
	for name, change := range map[string]func(*FaultClass){
		"no name":           func(c *FaultClass) { c.Name = " " },
		"no meaning":        func(c *FaultClass) { c.Meaning = "" },
		"no reason":         func(c *FaultClass) { c.Reason = "" },
		"no error":          func(c *FaultClass) { c.Match = nil },
		"the engine's name": func(c *FaultClass) { c.Name = FaultWorkspaceUnfit },
		"a registered name": func(c *FaultClass) { c.Name = faultTestDependency },
	} {
		t.Run(name, func(t *testing.T) {
			class := whole
			change(&class)
			var refused *FaultClassInvalidError
			if err := RegisterFaultClass(class); !stderrors.As(err, &refused) || !stderrors.Is(err, ErrFaultClassInvalid) {
				t.Fatalf("err = %v, want *FaultClassInvalidError", err)
			}
			if _, ok := DeclaredFault(sentinel); ok {
				t.Error("the refused class is classified")
			}
		})
	}
}

// TestRegisterFaultClass_RefusesTheEnginesJobFailureClasses: the engine acts
// on these names, so a fault declared under one would be charged, dropped or
// explained as something it is not.
func TestRegisterFaultClass_RefusesTheEnginesJobFailureClasses(t *testing.T) {
	for _, name := range []string{
		JobFailureClassAbandoned, JobFailureClassSuperseded, JobFailureClassStalled, FailureClassHook, FailureClassPanic,
	} {
		if !jobFailureClasses[name] {
			t.Errorf("the engine writes the class %q, and its set does not hold it", name)
		}
	}
	for name := range jobFailureClasses {
		t.Run(name, func(t *testing.T) {
			before := len(declaredFaults.classes)
			t.Cleanup(func() { declaredFaults.classes = declaredFaults.classes[:before] })
			sentinel := stderrors.New("test: a fault under the engine's name")
			err := RegisterFaultClass(FaultClass{Name: name, Meaning: "m", Reason: "r", Match: sentinel})
			var refused *FaultClassInvalidError
			if !stderrors.As(err, &refused) || refused.Name != name {
				t.Fatalf("err = %v, want *FaultClassInvalidError for %q", err, name)
			}
			if _, ok := DeclaredFault(sentinel); ok {
				t.Error("the refused class is classified")
			}
			if KnownFaultClass(name) {
				t.Error("the class is known as an environment fault")
			}
		})
	}
}
