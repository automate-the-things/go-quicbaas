//go:build rest

package rest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
)

// TestHandleServiceError_SchedulerInvalidJobIsBadRequest pins that a scheduler
// validation error answers 400 however it reaches the handler. The scheduler's
// error types have value receivers and the scheduler returns them by value, so
// a pointer-only match fell through to a 500 (go-quicbaas#1693).
func TestHandleServiceError_SchedulerInvalidJobIsBadRequest(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	invalid := scheduler.InvalidJobError{Field: "type", Message: "invalid job type"}

	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "invalid job by value", err: invalid, want: http.StatusBadRequest},
		{name: "invalid job by pointer", err: &scheduler.InvalidJobError{Field: "type", Message: "invalid job type"}, want: http.StatusBadRequest},
		{name: "invalid job wrapped value", err: fmt.Errorf("create: %w", invalid), want: http.StatusBadRequest},
		{name: "job not found by value", err: scheduler.JobNotFoundError{JobID: 42}, want: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/scheduler/jobs", nil)
			server.handleServiceError(w, r, tt.err)
			assert.Equal(t, tt.want, w.Code, "body: %s", w.Body.String())
		})
	}
}
