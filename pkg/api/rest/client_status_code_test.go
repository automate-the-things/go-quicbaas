//go:build rest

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

package rest

import (
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// TestRESTClient_StatusCode checks that each HTTP status gives the same error
// code on every path that reports one: a JSON error body, a body that is not
// JSON, and a refused prefix watch.
func TestRESTClient_StatusCode(t *testing.T) {
	const (
		text  = "secrets require an at-rest barrier: set seal.enabled"
		plain = text
		json  = `{"error":"` + text + `"}`
	)
	paths := []struct {
		name string
		body string
		call func(*RESTClient) error
	}{
		{name: "JSON body", body: json, call: guardTestCalls["request"]},
		{name: "plain body", body: plain, call: guardTestCalls["request"]},
		{name: "watch", body: json, call: guardTestCalls["watch"]},
	}
	for _, tt := range []struct {
		status int
		want   errors.ErrorCode
	}{
		{http.StatusBadRequest, errors.ErrInvalidInput},
		{http.StatusUnauthorized, errors.ErrUnauthorized},
		{http.StatusForbidden, errors.ErrForbidden},
		{http.StatusNotFound, errors.ErrNotFound},
		{http.StatusConflict, errors.ErrAlreadyExists},
		{http.StatusPreconditionFailed, errors.ErrPreconditionFailed},
		{http.StatusRequestTimeout, errors.ErrTimeout},
		{http.StatusTooManyRequests, errors.ErrResourceExhausted},
		{http.StatusServiceUnavailable, errors.ErrLeaderNotAvailable},
		{http.StatusNotImplemented, errors.ErrNotImplemented},
		{http.StatusInternalServerError, errors.ErrInternal},
		{http.StatusTeapot, errors.ErrInternal},
	} {
		for _, path := range paths {
			t.Run(http.StatusText(tt.status)+"/"+path.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte(path.body))
				}))
				defer server.Close()

				err := path.call(newGuardTestClient(t, server.URL))
				var qbErr *errors.QBError
				require.True(t, stderrors.As(err, &qbErr), "error is %T: %v", err, err)
				assert.Equal(t, tt.want, qbErr.Code)
				assert.ErrorContains(t, err, "seal.enabled")
			})
		}
	}
}
