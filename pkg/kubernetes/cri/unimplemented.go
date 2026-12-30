//go:build kubernetes && linux && cgo

package cri

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	runtimeapi "k8s.io/cri-api/pkg/apis/runtime/v1"
)

// Checkpoint and restore answer Unimplemented by decision, not for want of a
// slice: SPEC row kubernetes-cri requires it. A checkpoint writes a workload's
// memory, secrets included, to a file outside its isolation class.

func unimplemented(call string) error {
	return status.Errorf(codes.Unimplemented, "cri: %s is not supported by this runtime", call)
}

// CheckpointContainer answers Unimplemented.
func (*Server) CheckpointContainer(context.Context, *runtimeapi.CheckpointContainerRequest) (*runtimeapi.CheckpointContainerResponse, error) {
	return nil, unimplemented("CheckpointContainer")
}

// CheckpointPod answers Unimplemented.
func (*Server) CheckpointPod(context.Context, *runtimeapi.CheckpointPodRequest) (*runtimeapi.CheckpointPodResponse, error) {
	return nil, unimplemented("CheckpointPod")
}

// RestorePod answers Unimplemented.
func (*Server) RestorePod(context.Context, *runtimeapi.RestorePodRequest) (*runtimeapi.RestorePodResponse, error) {
	return nil, unimplemented("RestorePod")
}
