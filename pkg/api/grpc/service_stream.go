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
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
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
// its text. Canceled, DeadlineExceeded and Unimplemented are listed too: when
// an upstream status carries one of them, its text is also that component's.
var serverStatusCodes = map[codes.Code]bool{
	codes.Unknown:           true,
	codes.Internal:          true,
	codes.Unavailable:       true,
	codes.DataLoss:          true,
	codes.ResourceExhausted: true,
	codes.Canceled:          true,
	codes.DeadlineExceeded:  true,
	codes.Unimplemented:     true,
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

// echoesErrorText reports whether an error of class code may carry its own
// text to the caller. It is errors.DescribesRequest without the two timeout
// classes, for which REST answers a fixed text and never the cause.
func echoesErrorText(code errors.ErrorCode) bool {
	return errors.DescribesRequest(code) && code != errors.ErrTimeout && code != errors.ErrDeadlineExceeded
}

// toSanitizedServiceError maps a service error to a gRPC status under the
// REST disclosure rule and precedence. A replay-unsafe failure is Internal and
// a leader loss inside a server-class error is Unavailable. A wrapped context
// error carries only the sentinel's text. A status whose code describes the
// server keeps its code but carries errMsgServerFailure. A typed error keeps
// its text only when echoesErrorText allows it; any other keeps its code and
// carries errMsgServerFailure. A request-class status is rebuilt from its own
// code and message, and anything else is Internal.
func toSanitizedServiceError(err error) error {
	if err == nil {
		return nil
	}
	var qbErr *errors.QBError
	typed := stderrors.As(err, &qbErr)
	requestClass := typed && errors.DescribesRequest(qbErr.Code)

	// REST's precedence (rest.handleServiceError): a replay-unsafe failure
	// is final, then a leader loss is transient whatever server class wraps it.
	if iam.IsReplayUnsafe(err) {
		if !requestClass || qbErr.Code.HTTPStatus() >= 500 || qbErr.IsRetryable() {
			return status.Error(codes.Internal, errMsgServerFailure)
		}
	} else if iam.IsLeaderLoss(err) && !requestClass {
		return status.Error(codes.Unavailable, errMsgServerFailure)
	}

	// Only the sentinel's own text: a wrapper may name a path or a peer.
	if stderrors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, context.Canceled.Error())
	}
	if stderrors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, context.DeadlineExceeded.Error())
	}

	var carrier interface{ GRPCStatus() *status.Status }
	var st *status.Status
	if stderrors.As(err, &carrier) {
		st = carrier.GRPCStatus()
	}
	if st != nil && serverStatusCodes[st.Code()] {
		return status.Error(st.Code(), errMsgServerFailure)
	}
	if typed {
		if echoesErrorText(qbErr.Code) {
			return status.Error(errorCodeToGRPCCode(qbErr.Code), qbErr.Error())
		}
		return status.Error(errorCodeToGRPCCode(qbErr.Code), errMsgServerFailure)
	}
	// A request-class status is rebuilt from its own code and message, so
	// neither a wrapper's text nor its details reach the caller.
	if st != nil && st.Code() != codes.OK {
		return status.Error(st.Code(), st.Message())
	}
	return status.Error(codes.Internal, errMsgServerFailure)
}
