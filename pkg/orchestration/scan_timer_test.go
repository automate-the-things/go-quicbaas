package orchestration

import (
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/recordlog"
)

func TestScanTimerReportsSlowScan(t *testing.T) {
	logger := recordlog.New()
	timer := &scanTimer{start: time.Now().Add(-2 * slowScanThreshold)}
	timer.observe(10)
	timer.observe(32)

	timer.warnIfSlow(logger, "jobs", "acme")

	got := logger.AtLevel("WARN")
	if !strings.Contains(got, "2 records, 42 value bytes") || !strings.Contains(got, "tenant acme") {
		t.Fatalf("warning %q lacks the scan's shape", got)
	}
}

func TestScanTimerQuietWhenFast(t *testing.T) {
	logger := recordlog.New()
	timer := newScanTimer()
	timer.observe(10)

	timer.warnIfSlow(logger, "jobs", "acme")

	if got := logger.AtLevel("WARN"); got != "" {
		t.Fatalf("a fast scan was reported: %s", got)
	}
}
