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

package capabilities

import (
	"context"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestNoOrchestrationImport keeps the server's orchestration package out of
// the report's non-test files: the report reads the agent service through
// the interface it declares.
func TestNoOrchestrationImport(t *testing.T) {
	const forbidden = "github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: import %s: %v", name, imp.Path.Value, err)
			}
			if path == forbidden || strings.HasPrefix(path, forbidden+"/") {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no non-test Go files found in the package directory")
	}
}

// rotationBackend is the smallest agent backend NewAgentService takes.
type rotationBackend struct{}

func (rotationBackend) Spawn(_ context.Context, req *orchestration.SpawnRequest) (*orchestration.Session, error) {
	return &orchestration.Session{ID: "rot-1", ProjectID: req.ProjectID, Status: orchestration.SessionStateActive}, nil
}

func (rotationBackend) Prompt(context.Context, *orchestration.PromptRequest) (*orchestration.PromptResponse, error) {
	return &orchestration.PromptResponse{}, nil
}

func (rotationBackend) Status(_ context.Context, sessionID string) (*orchestration.SessionStatus, error) {
	return &orchestration.SessionStatus{SessionID: sessionID, State: orchestration.SessionStateIdle}, nil
}

func (rotationBackend) Close(context.Context, string) error { return nil }

func (rotationBackend) Capabilities() orchestration.BackendCapabilities {
	return orchestration.BackendCapabilities{}
}

func (rotationBackend) Type() string { return "rot" }

func (rotationBackend) ToolGuidance() string { return "" }

// quietLogger discards every log line.
type quietLogger struct{}

func (quietLogger) Debug(string, ...any)                                  {}
func (quietLogger) Debugf(string, ...interface{})                         {}
func (quietLogger) Info(string, ...any)                                   {}
func (quietLogger) Infof(string, ...interface{})                          {}
func (quietLogger) Warn(string, ...any)                                   {}
func (quietLogger) Warnf(string, ...interface{})                          {}
func (quietLogger) Error(string, ...any)                                  {}
func (quietLogger) Errorf(string, ...interface{})                         {}
func (quietLogger) Fatal(string)                                          {}
func (quietLogger) Fatalf(string, ...interface{})                         {}
func (l quietLogger) WithField(string, interface{}) interfaces.Logger     { return l }
func (l quietLogger) WithFields(map[string]interface{}) interfaces.Logger { return l }
func (l quietLogger) WithError(error) interfaces.Logger                   { return l }

// plainAgentService is an agent service with no rotation verb.
type plainAgentService struct {
	orchestration.AgentService
}

// refusingAgentService says that its rotation verb is not available.
type refusingAgentService struct {
	orchestration.AgentService
}

func (refusingAgentService) SupportsSessionRotation() bool { return false }

func TestCapabilitiesBuild_SessionRotation(t *testing.T) {
	real, err := orchestration.NewAgentService(orchestration.NewInMemoryAgentStore(),
		map[string]orchestration.AgentBackend{"rot": rotationBackend{}}, quietLogger{})
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	cases := []struct {
		name       string
		agent      orchestration.AgentService
		configured bool
		reason     string
	}{
		{"real agent service", real, true, ""},
		{"agent service without rotation", plainAgentService{}, false, ReasonNoSessionRotation},
		{"agent service refusing rotation", refusingAgentService{}, false, ReasonNoSessionRotation},
		{"no agent service", nil, false, ReasonNoAgent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := testutil.NewMockQuicBaaS()
			m.On("Messaging").Return(nil)
			m.AgentServiceOverride = tc.agent
			sub := Build(m, Probes{}).Subsystems[SubsystemSessionRotation]
			if !sub.Served || sub.Configured != tc.configured || sub.Reason != tc.reason {
				t.Errorf("session_rotation = %+v, want served, configured %v, reason %q", sub, tc.configured, tc.reason)
			}
		})
	}
}
