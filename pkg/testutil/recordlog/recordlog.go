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

// Package recordlog is a logger for tests that keeps every line it is given.
package recordlog

import (
	"fmt"
	"strings"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// Logger captures formatted log lines, with their level, so a test can assert on
// exactly what was emitted. Modelled on the "token never in argv"
// guard in pkg/service (TestGitProvisioner_TokenAuth_TokenNeverInArgs), which
// proves the same property for the git credential path.
type Logger struct {
	mu    sync.Mutex
	lines []string
}

// New returns an empty Logger.
func New() *Logger { return &Logger{} }

func (l *Logger) record(line string) {
	l.mu.Lock()
	l.lines = append(l.lines, line)
	l.mu.Unlock()
}

// All returns every recorded line joined by newlines.
func (l *Logger) All() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// AtLevel returns only the lines recorded at the given level prefix.
func (l *Logger) AtLevel(level string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var kept []string
	for _, line := range l.lines {
		if strings.HasPrefix(line, level+": ") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func (l *Logger) Debug(msg string, args ...any) { l.record("DEBUG: " + msg) }
func (l *Logger) Debugf(format string, args ...interface{}) {
	l.record("DEBUG: " + fmt.Sprintf(format, args...))
}
func (l *Logger) Info(msg string, args ...any) { l.record("INFO: " + msg) }
func (l *Logger) Infof(format string, args ...interface{}) {
	l.record("INFO: " + fmt.Sprintf(format, args...))
}
func (l *Logger) Warn(msg string, args ...any) { l.record("WARN: " + msg) }
func (l *Logger) Warnf(format string, args ...interface{}) {
	l.record("WARN: " + fmt.Sprintf(format, args...))
}
func (l *Logger) Error(msg string, args ...any) { l.record("ERROR: " + msg) }
func (l *Logger) Errorf(format string, args ...interface{}) {
	l.record("ERROR: " + fmt.Sprintf(format, args...))
}
func (l *Logger) Fatal(msg string) { l.record("FATAL: " + msg) }
func (l *Logger) Fatalf(format string, args ...interface{}) {
	l.record("FATAL: " + fmt.Sprintf(format, args...))
}
func (l *Logger) WithField(string, interface{}) interfaces.Logger     { return l }
func (l *Logger) WithFields(map[string]interface{}) interfaces.Logger { return l }
func (l *Logger) WithError(error) interfaces.Logger                   { return l }

var _ interfaces.Logger = (*Logger)(nil)
