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

package grpc

import (
	"context"
	stderrors "errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// errMsgServerFailure is the status message for any error that describes the
// server rather than the caller's request. It is the sentence REST answers
// with for the same classes (rest.ErrMsgServerFailure): the status code
// already carries everything a client can branch on, and the cause goes to
// the server log, where an operator can act on it.
const errMsgServerFailure = "the request could not be completed"

// serverStatusCodes are the gRPC codes that describe the server rather than
// the caller's request. A status error carrying one of them, whoever built it
// (a sink, a store, a peer), keeps its code but not its text: the text is
// that component's, and may name a path, a peer or a shard. Every other code
// describes the request, as errors.DescribesRequest's classes do, and keeps
// its text.
var serverStatusCodes = map[codes.Code]bool{
	codes.Unknown:           true,
	codes.Internal:          true,
	codes.Unavailable:       true,
	codes.DataLoss:          true,
	codes.ResourceExhausted: true,
}

// startServiceStream runs a streaming service call in its own goroutine and
// returns the channel it streams results on and a channel that yields the
// call's error exactly once.
//
// Every streaming service method closes its result channel before it returns,
// so a caller that drains the results and then reads the error sees one
// outcome per call: the error can neither be missed nor race the last result.
func startServiceStream[T any](call func(chan<- T) error) (<-chan T, <-chan error) {
	results := make(chan T, 1)
	errChan := make(chan error, 1)
	go func() {
		errChan <- call(results)
	}()
	return results, errChan
}

// streamServiceFailure records a failed streaming service call and returns the
// gRPC status the caller receives in its place.
func (s *Server) streamServiceFailure(method string, err error) error {
	s.metrics.requestsTotal.With(method, "error").Inc()
	s.logger.WithError(err).Error(method + " operation failed")
	return toSanitizedServiceError(err)
}

// toSanitizedServiceError maps a service error to a gRPC status under the
// REST disclosure rule: request-class errors keep their text, server-class
// errors keep their code but carry errMsgServerFailure.
func toSanitizedServiceError(err error) error {
	if err == nil {
		return nil
	}
	if st, ok := status.FromError(err); ok {
		// A wrapped status is found too; either way a server-class status
		// is rebuilt from its code alone, so its upstream message and
		// details never reach the caller.
		if serverStatusCodes[st.Code()] {
			return status.Error(st.Code(), errMsgServerFailure)
		}
		return st.Err()
	}
	if stderrors.Is(err, context.Canceled) || stderrors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}

	var qbErr *errors.QBError
	if !stderrors.As(err, &qbErr) {
		return status.Error(codes.Internal, errMsgServerFailure)
	}
	// The request classes are REST's (errors.DescribesRequest): one list, so
	// a class REST echoes is echoed here, and a class added later is
	// sanitized on both until someone decides it is safe.
	if errors.DescribesRequest(qbErr.Code) {
		return toProtoError(qbErr)
	}
	return status.Error(errorCodeToGRPCCode(qbErr.Code), errMsgServerFailure)
}
