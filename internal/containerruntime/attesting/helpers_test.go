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

package attesting

import (
	"errors"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// containerTestLogger implements interfaces.Logger for container runtime tests.
type containerTestLogger struct {
	t *testing.T
}

func (l *containerTestLogger) Debug(msg string, args ...any) { l.t.Helper(); l.t.Log("DEBUG: " + msg) }

func (l *containerTestLogger) Debugf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("DEBUG: "+format, args...)
}

func (l *containerTestLogger) Info(msg string, args ...any) { l.t.Helper(); l.t.Log("INFO: " + msg) }

func (l *containerTestLogger) Infof(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("INFO: "+format, args...)
}

func (l *containerTestLogger) Warn(msg string, args ...any) { l.t.Helper(); l.t.Log("WARN: " + msg) }

func (l *containerTestLogger) Warnf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("WARN: "+format, args...)
}

func (l *containerTestLogger) Error(msg string, args ...any) { l.t.Helper(); l.t.Log("ERROR: " + msg) }

func (l *containerTestLogger) Errorf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Logf("ERROR: "+format, args...)
}

func (l *containerTestLogger) Fatal(msg string) { l.t.Helper(); l.t.Fatal("FATAL: " + msg) }

func (l *containerTestLogger) Fatalf(format string, args ...interface{}) {
	l.t.Helper()
	l.t.Fatalf("FATAL: "+format, args...)
}

func (l *containerTestLogger) WithField(key string, value interface{}) interfaces.Logger { return l }

func (l *containerTestLogger) WithFields(fields map[string]interface{}) interfaces.Logger { return l }

func (l *containerTestLogger) WithError(err error) interfaces.Logger { return l }

func newContainerTestLogger(t *testing.T) *containerTestLogger {
	return &containerTestLogger{t: t}
}

// errNoExecInThisTest is what a fake container runtime answers when a test
// that arranged no container command is asked to run one. Answering an empty
// success instead would let a caller's command silently do nothing and the
// test pass on it.
var errNoExecInThisTest = errors.New("this fake runs no container commands")
