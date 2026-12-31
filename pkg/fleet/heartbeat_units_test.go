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

//go:build linux

package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unitreport"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// controlPlaneReadLimit is how much of a heartbeat the control plane reads.
const controlPlaneReadLimit = 64 << 10

// unitBeat is the units part of a heartbeat's body.
type unitBeat struct {
	Units      []unitreport.Report `json:"units"`
	UnitsTotal *int                `json:"units_total"`
	raw        string
}

func decodeUnitBeat(t *testing.T, body string) unitBeat {
	t.Helper()
	beat := unitBeat{raw: body}
	require.NoError(t, json.Unmarshal([]byte(body), &beat), body)
	return beat
}

// beatsOf runs a daemon that supervises units and returns the bodies an HTTP
// server receives from it.
func beatsOf(t *testing.T, units UnitSupervisor) <-chan string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	bodies := make(chan string)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, controlPlaneReadLimit))
		assert.NoError(t, err)
		w.WriteHeader(http.StatusOK)
		select {
		case bodies <- string(body):
		case <-ctx.Done():
		}
	}))
	t.Cleanup(srv.Close)
	sender, err := NewHTTPHeartbeatSender(HTTPHeartbeatConfig{
		ServerAddr: srv.URL,
		TenantID:   "tenant-a",
		HTTPClient: tlsClientFromServer(srv),
		Tokens:     &staticToken{tokens: []string{"tok-1"}},
		Logger:     newTestLogger(t),
	})
	require.NoError(t, err)
	cfg := newTestConfig(t)
	cfg.HeartbeatInterval = 5 * time.Millisecond
	d, err := NewDaemon(cfg, DaemonDeps{
		Runtime:     newTestRuntime(t),
		Enroller:    &fakeEnroller{identity: &orchestration.AgentIdentity{AgentID: "agent-test", TenantID: cfg.TenantID}},
		SpawnServer: &loggingSpawnServer{log: &eventLog{}},
		Heartbeat:   sender,
		Logger:      newTestLogger(t),
		Units:       units,
	})
	require.NoError(t, err)
	require.NoError(t, d.Start(context.Background()))
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, d.Stop(context.Background()))
	})
	return bodies
}

// A unit that used up its restart budget is named by the heartbeat, with how
// its last run ended and how often it was restarted.
func TestHeartbeat_CarriesADownUnit(t *testing.T) {
	units := newVerbUnits(t, &procLauncher{crashes: "db"})
	bodies := beatsOf(t, units)
	deadline := time.After(20 * time.Second)
	last := ""
	for {
		select {
		case last = <-bodies:
		case <-deadline:
			t.Fatalf("no heartbeat names the down unit; the last one was %s", last)
		}
		beat := decodeUnitBeat(t, last)
		if len(beat.Units) != 3 || beat.Units[0].State != "exhausted" || beat.Units[1].State != "running" {
			continue
		}
		require.NotNil(t, beat.UnitsTotal)
		assert.Equal(t, 3, *beat.UnitsTotal)
		db := beat.Units[0]
		assert.Equal(t, "db", db.Unit)
		assert.Equal(t, 1, db.Restarts)
		require.NotNil(t, db.LastExit)
		assert.NotZero(t, db.LastExit.PID)
		assert.Contains(t, db.LastExit.Cause, "exit status 1")
		assert.WithinDuration(t, time.Now(), db.LastExit.At, time.Minute)
		assert.Equal(t, "cache", beat.Units[1].Unit)
		assert.Equal(t, "web", beat.Units[2].Unit)
		return
	}
}

func TestHeartbeat_WithoutASupervisorCarriesNoUnits(t *testing.T) {
	body := <-beatsOf(t, nil)
	assert.True(t, json.Valid([]byte(body)))
	assert.NotContains(t, body, `"units`)
}

func TestHeartbeatRequestBody_ASupervisorWithoutUnits(t *testing.T) {
	beat := decodeUnitBeat(t, heartbeatRequestBody(HeartbeatStatus{Units: []unitreport.Report{}}))
	assert.Contains(t, beat.raw, `"units":[]`)
	require.NotNil(t, beat.UnitsTotal)
	assert.Zero(t, *beat.UnitsTotal)
}

// More units than the bound holds: the body stays valid JSON the control
// plane reads whole, the down units come first, and the total counts all.
func TestHeartbeatRequestBody_BoundsTheUnits(t *testing.T) {
	const total = 500
	// Every byte of these texts takes six in JSON.
	long := strings.Repeat("\x01", 256)
	var reports []unitreport.Report
	for i := range total {
		state := "running"
		switch i {
		case total - 1:
			state = "exhausted"
		case total - 2:
			state = "failed"
		}
		reports = append(reports, unitreport.Report{
			Unit: fmt.Sprintf("unit-%03d", i), State: state, Restarts: i, ExitHookError: long,
			LastExit: &unitreport.Exit{PID: i, Cause: long, At: time.Now()},
		})
	}
	body := heartbeatRequestBody(HeartbeatStatus{Units: reports})
	assert.Less(t, len(body), controlPlaneReadLimit)
	beat := decodeUnitBeat(t, body)
	require.NotNil(t, beat.UnitsTotal)
	assert.Equal(t, total, *beat.UnitsTotal)

	var sent struct {
		Units json.RawMessage `json:"units"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &sent))
	assert.LessOrEqual(t, len(sent.Units), 24<<10)
	next, err := json.Marshal(reports[len(beat.Units)-2])
	require.NoError(t, err)
	assert.Greater(t, len(sent.Units)+len(",")+len(next), 24<<10, "one more unit had room")

	want := []string{"unit-498", "unit-499"}
	for i := range len(beat.Units) - 2 {
		want = append(want, fmt.Sprintf("unit-%03d", i))
	}
	var got []string
	for _, report := range beat.Units {
		got = append(got, report.Unit)
	}
	assert.Equal(t, want, got)
	assert.Equal(t, "unit-000", reports[0].Unit, "the caller's reports were reordered")
}
