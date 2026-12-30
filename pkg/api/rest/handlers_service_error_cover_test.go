//go:build rest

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

package rest

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
)

// handleServiceError maps each known error class to the correct HTTP status.
func TestHandleServiceError_QBErrorCodes(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	tests := []struct {
		name string
		code qberrors.ErrorCode
		want int
	}{
		{"not_found", qberrors.ErrNotFound, qberrors.ErrNotFound.HTTPStatus()},
		{"invalid_input", qberrors.ErrInvalidInput, qberrors.ErrInvalidInput.HTTPStatus()},
		{"validation", qberrors.ErrValidation, qberrors.ErrValidation.HTTPStatus()},
		{"forbidden", qberrors.ErrForbidden, qberrors.ErrForbidden.HTTPStatus()},
		{"not_allowed", qberrors.ErrNotAllowed, qberrors.ErrNotAllowed.HTTPStatus()},
		{"unauthorized", qberrors.ErrUnauthorized, qberrors.ErrUnauthorized.HTTPStatus()},
		{"conflict", qberrors.ErrConflict, qberrors.ErrConflict.HTTPStatus()},
		{"already_exists", qberrors.ErrAlreadyExists, qberrors.ErrAlreadyExists.HTTPStatus()},
		{"unavailable", qberrors.ErrUnavailable, qberrors.ErrUnavailable.HTTPStatus()},
		{"storage", qberrors.ErrStorage, qberrors.ErrStorage.HTTPStatus()},
		{"internal", qberrors.ErrInternal, qberrors.ErrInternal.HTTPStatus()},
		{"unknown", qberrors.ErrUnknown, qberrors.ErrUnknown.HTTPStatus()},
		{"timeout", qberrors.ErrTimeout, qberrors.ErrTimeout.HTTPStatus()},
		{"leader_not_available", qberrors.ErrLeaderNotAvailable, qberrors.ErrLeaderNotAvailable.HTTPStatus()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/x", nil)
			server.handleServiceError(w, r, qberrors.New(tt.code, "op", "boom"))
			assert.Equal(t, tt.want, w.Code)
		})
	}
}

func TestHandleServiceError_SchedulerErrors(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	tests := []struct {
		name string
		err  error
		want int
	}{
		{"job_not_found", &scheduler.JobNotFoundError{JobID: 1}, http.StatusNotFound},
		{"job_already_exists", &scheduler.JobAlreadyExistsError{JobID: 1, Name: "n"}, http.StatusConflict},
		{"invalid_job", &scheduler.InvalidJobError{Field: "type", Message: "bad"}, http.StatusBadRequest},
		{"invalid_schedule", &scheduler.InvalidScheduleError{Schedule: "x"}, http.StatusBadRequest},
		{"handler_not_found", &scheduler.HandlerNotFoundError{Handler: "h"}, http.StatusNotFound},
		{"job_timeout", &scheduler.JobTimeoutError{JobID: 1}, http.StatusGatewayTimeout},
		{"max_retries", &scheduler.MaxRetriesExceededError{JobID: 1, MaxRetries: 3}, http.StatusTooManyRequests},
		{"scheduler_stopped", &scheduler.SchedulerStoppedError{}, http.StatusServiceUnavailable},
		{"unauthorized", &scheduler.UnauthorizedError{TenantID: "t", JobID: 1, Op: "x"}, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/x", nil)
			server.handleServiceError(w, r, tt.err)
			assert.Equal(t, tt.want, w.Code)
		})
	}
}

// TestSchedulerHandler_ErrorStatus sends every error of the scheduler package
// through a scheduler route, as the engine returns it (a value), as a pointer
// and wrapped. A server failure answers the stable sentence only.
func TestSchedulerHandler_ErrorStatus(t *testing.T) {
	const inner = "open /var/lib/store/jobs.db: input/output error"
	cause := stderrors.New(inner)

	tests := []struct {
		name    string
		err     error
		want    int
		message string // empty: the stable server-failure sentence
	}{
		{"job_not_found", scheduler.JobNotFoundError{JobID: 7}, http.StatusNotFound, "job not found: 7"},
		{"job_not_found_pointer", &scheduler.JobNotFoundError{JobID: 7}, http.StatusNotFound, "job not found: 7"},
		{"job_already_exists", scheduler.JobAlreadyExistsError{JobID: 7, Name: "n"}, http.StatusConflict, "job already exists: n"},
		{"job_already_exists_pointer", &scheduler.JobAlreadyExistsError{JobID: 7, Name: "n"}, http.StatusConflict, "job already exists: n"},
		{"invalid_job", scheduler.InvalidJobError{Field: "name", Message: "job name is required"}, http.StatusBadRequest, "job name is required"},
		{"invalid_job_pointer", &scheduler.InvalidJobError{Field: "name", Message: "job name is required"}, http.StatusBadRequest, "job name is required"},
		{"wrong_state", scheduler.InvalidJobError{Field: "status", Message: "only paused jobs can be resumed"}, http.StatusConflict, "only paused jobs can be resumed"},
		{"wrong_state_pointer", &scheduler.InvalidJobError{Field: "status", Message: "only paused jobs can be resumed"}, http.StatusConflict, "only paused jobs can be resumed"},
		{"invalid_schedule", scheduler.InvalidScheduleError{Schedule: "x"}, http.StatusBadRequest, "invalid schedule: x"},
		{"invalid_schedule_pointer", &scheduler.InvalidScheduleError{Schedule: "x"}, http.StatusBadRequest, "invalid schedule: x"},
		{"handler_not_found", scheduler.HandlerNotFoundError{Handler: "h"}, http.StatusNotFound, "handler not found: h"},
		{"handler_not_found_pointer", &scheduler.HandlerNotFoundError{Handler: "h"}, http.StatusNotFound, "handler not found: h"},
		{"platform_handler", scheduler.PlatformHandlerError{Handler: "h", TenantID: "t"}, http.StatusForbidden, "handler h is platform-owned"},
		{"platform_handler_pointer", &scheduler.PlatformHandlerError{Handler: "h", TenantID: "t"}, http.StatusForbidden, "handler h is platform-owned"},
		{"unauthorized", scheduler.UnauthorizedError{TenantID: "t", JobID: 7, Op: "delete"}, http.StatusForbidden, "cannot delete job 7"},
		{"unauthorized_pointer", &scheduler.UnauthorizedError{TenantID: "t", JobID: 7, Op: "delete"}, http.StatusForbidden, "cannot delete job 7"},
		{"job_timeout", scheduler.JobTimeoutError{JobID: 7}, http.StatusGatewayTimeout, "timeout"},
		{"job_timeout_pointer", &scheduler.JobTimeoutError{JobID: 7}, http.StatusGatewayTimeout, "timeout"},
		{"max_retries", scheduler.MaxRetriesExceededError{JobID: 7, MaxRetries: 3, LastError: cause}, http.StatusTooManyRequests, "job 7 exceeded max retries (3)"},
		{"max_retries_pointer", &scheduler.MaxRetriesExceededError{JobID: 7, MaxRetries: 3, LastError: cause}, http.StatusTooManyRequests, "job 7 exceeded max retries (3)"},
		{"scheduler_stopped", scheduler.SchedulerStoppedError{}, http.StatusServiceUnavailable, "scheduler is stopped"},
		{"scheduler_stopped_pointer", &scheduler.SchedulerStoppedError{}, http.StatusServiceUnavailable, "scheduler is stopped"},
		{"storage", scheduler.ErrStorageError{Op: "GetJob", Cause: cause}, http.StatusInternalServerError, ""},
		{"storage_pointer", &scheduler.ErrStorageError{Op: "GetJob", Cause: cause}, http.StatusInternalServerError, ""},
		{"handler_failed", scheduler.HandlerFailedError{Handler: "h", JobID: 7, Cause: cause}, http.StatusInternalServerError, ""},
		{"scheduler_error", &scheduler.SchedulerError{Code: scheduler.ErrCodeStorageError, Op: "Start", Message: inner, Err: cause}, http.StatusInternalServerError, ""},
		{"run_interrupted", scheduler.RunInterruptedError{JobID: 7}, http.StatusInternalServerError, ""},
		{"claim_unsupported", scheduler.ClaimUnsupportedError{Backend: "b"}, http.StatusInternalServerError, ""},
		{"invalid_firing_claim", scheduler.InvalidFiringClaimError{Field: "job_id", Message: "zero"}, http.StatusInternalServerError, ""},
		{"delete_incomplete", &scheduler.JobDeleteIncompleteError{Cause: cause}, http.StatusInternalServerError, ""},
		{"unknown", cause, http.StatusInternalServerError, ""},
	}
	for _, tt := range tests {
		for form, err := range map[string]error{
			"plain":   tt.err,
			"wrapped": fmt.Errorf("scheduler adapter: %w", tt.err),
		} {
			t.Run(tt.name+"/"+form, func(t *testing.T) {
				server, mockSvc, cleanup := setupSchedulerMockServer(t)
				defer cleanup()
				mockSvc.schedulerService.On("CreateJob", mock.Anything, mock.Anything).Return(nil, err).Once()

				w := postCreateSchedulerJob(t, server)

				assert.Equal(t, tt.want, w.Code)
				got := decodeErrorResponse(t, w).Error
				assert.NotContains(t, got, inner)
				if tt.message != "" {
					assert.Contains(t, got, tt.message)
					return
				}
				assert.Contains(t, got, ErrMsgServerFailure)
				assert.NotContains(t, got, tt.err.Error())
			})
		}
	}
}

func TestHandleServiceError_GenericFallback(t *testing.T) {
	server, _, cleanup := setupMockServer(t)
	defer cleanup()

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	server.handleServiceError(w, r, stderrors.New("totally unexpected"))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
