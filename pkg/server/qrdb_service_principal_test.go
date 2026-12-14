//go:build !integration

package server

import (
	"context"
	"errors"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

type boundCtxKey struct{}

// recordingVectorClient is a VectorClient whose every overridden verb records
// whether the context it received was bound by the service-principal binder.
type recordingVectorClient struct {
	qrdbtransport.VectorClient
	calls map[string]bool
}

func (r *recordingVectorClient) seen(ctx context.Context, op string) {
	bound, _ := ctx.Value(boundCtxKey{}).(bool)
	r.calls[op] = bound
}

func (r *recordingVectorClient) CreateNamespace(ctx context.Context, _ *qrdbtransport.CreateNamespaceRequest) (*qrdbtransport.CreateNamespaceResponse, error) {
	r.seen(ctx, "CreateNamespace")
	return &qrdbtransport.CreateNamespaceResponse{}, nil
}

func (r *recordingVectorClient) UpdateNamespace(ctx context.Context, _ *qrdbtransport.UpdateNamespaceRequest) (*qrdbtransport.UpdateNamespaceResponse, error) {
	r.seen(ctx, "UpdateNamespace")
	return &qrdbtransport.UpdateNamespaceResponse{}, nil
}

func (r *recordingVectorClient) DeleteNamespace(ctx context.Context, _ *qrdbtransport.DeleteNamespaceRequest) (*qrdbtransport.DeleteNamespaceResponse, error) {
	r.seen(ctx, "DeleteNamespace")
	return &qrdbtransport.DeleteNamespaceResponse{}, nil
}

func (r *recordingVectorClient) ListNamespaces(ctx context.Context, _ *qrdbtransport.ListNamespacesRequest) (*qrdbtransport.ListNamespacesResponse, error) {
	r.seen(ctx, "ListNamespaces")
	return &qrdbtransport.ListNamespacesResponse{}, nil
}

func (r *recordingVectorClient) GetNamespaceInfo(ctx context.Context, _ *qrdbtransport.GetNamespaceInfoRequest) (*qrdbtransport.GetNamespaceInfoResponse, error) {
	r.seen(ctx, "GetNamespaceInfo")
	return &qrdbtransport.GetNamespaceInfoResponse{}, nil
}

func (r *recordingVectorClient) UpsertVector(ctx context.Context, _ *qrdbtransport.UpsertVectorRequest) (*qrdbtransport.UpsertVectorResponse, error) {
	r.seen(ctx, "UpsertVector")
	return &qrdbtransport.UpsertVectorResponse{}, nil
}

func (r *recordingVectorClient) GetVector(ctx context.Context, _ *qrdbtransport.GetVectorRequest) (*qrdbtransport.GetVectorResponse, error) {
	r.seen(ctx, "GetVector")
	return &qrdbtransport.GetVectorResponse{}, nil
}

func (r *recordingVectorClient) DeleteVector(ctx context.Context, _ *qrdbtransport.DeleteVectorRequest) (*qrdbtransport.DeleteVectorResponse, error) {
	r.seen(ctx, "DeleteVector")
	return &qrdbtransport.DeleteVectorResponse{}, nil
}

func (r *recordingVectorClient) BatchUpsert(ctx context.Context, _ *qrdbtransport.BatchUpsertRequest) (*qrdbtransport.BatchUpsertResponse, error) {
	r.seen(ctx, "BatchUpsert")
	return &qrdbtransport.BatchUpsertResponse{}, nil
}

func (r *recordingVectorClient) BatchDeleteVectors(ctx context.Context, _ *qrdbtransport.BatchDeleteVectorsRequest) (*qrdbtransport.BatchDeleteVectorsResponse, error) {
	r.seen(ctx, "BatchDeleteVectors")
	return &qrdbtransport.BatchDeleteVectorsResponse{}, nil
}

func (r *recordingVectorClient) ListVectors(ctx context.Context, _ *qrdbtransport.ListVectorsRequest) (*qrdbtransport.ListVectorsResponse, error) {
	r.seen(ctx, "ListVectors")
	return &qrdbtransport.ListVectorsResponse{}, nil
}

func (r *recordingVectorClient) GetIndexStats(ctx context.Context, _ *qrdbtransport.GetIndexStatsRequest) (*qrdbtransport.GetIndexStatsResponse, error) {
	r.seen(ctx, "GetIndexStats")
	return &qrdbtransport.GetIndexStatsResponse{}, nil
}

func (r *recordingVectorClient) CompactNamespace(ctx context.Context, _ *qrdbtransport.CompactNamespaceRequest) (*qrdbtransport.CompactNamespaceResponse, error) {
	r.seen(ctx, "CompactNamespace")
	return &qrdbtransport.CompactNamespaceResponse{}, nil
}

func (r *recordingVectorClient) GetCompactionProgress(ctx context.Context, _ *qrdbtransport.GetCompactionProgressRequest) (*qrdbtransport.GetCompactionProgressResponse, error) {
	r.seen(ctx, "GetCompactionProgress")
	return &qrdbtransport.GetCompactionProgressResponse{}, nil
}

// callEveryServiceVectorVerb drives each verb serviceVectorClient wraps and
// returns each verb's error by name.
func callEveryServiceVectorVerb(ctx context.Context, c *serviceVectorClient) map[string]error {
	errs := map[string]error{}
	_, errs["CreateNamespace"] = c.CreateNamespace(ctx, &qrdbtransport.CreateNamespaceRequest{})
	_, errs["UpdateNamespace"] = c.UpdateNamespace(ctx, &qrdbtransport.UpdateNamespaceRequest{})
	_, errs["DeleteNamespace"] = c.DeleteNamespace(ctx, &qrdbtransport.DeleteNamespaceRequest{})
	_, errs["ListNamespaces"] = c.ListNamespaces(ctx, &qrdbtransport.ListNamespacesRequest{})
	_, errs["GetNamespaceInfo"] = c.GetNamespaceInfo(ctx, &qrdbtransport.GetNamespaceInfoRequest{})
	_, errs["UpsertVector"] = c.UpsertVector(ctx, &qrdbtransport.UpsertVectorRequest{})
	_, errs["GetVector"] = c.GetVector(ctx, &qrdbtransport.GetVectorRequest{})
	_, errs["DeleteVector"] = c.DeleteVector(ctx, &qrdbtransport.DeleteVectorRequest{})
	_, errs["BatchUpsert"] = c.BatchUpsert(ctx, &qrdbtransport.BatchUpsertRequest{})
	_, errs["BatchDeleteVectors"] = c.BatchDeleteVectors(ctx, &qrdbtransport.BatchDeleteVectorsRequest{})
	_, errs["ListVectors"] = c.ListVectors(ctx, &qrdbtransport.ListVectorsRequest{})
	_, errs["GetIndexStats"] = c.GetIndexStats(ctx, &qrdbtransport.GetIndexStatsRequest{})
	_, errs["CompactNamespace"] = c.CompactNamespace(ctx, &qrdbtransport.CompactNamespaceRequest{})
	_, errs["GetCompactionProgress"] = c.GetCompactionProgress(ctx, &qrdbtransport.GetCompactionProgressRequest{})
	return errs
}

func TestServiceVectorClient_RunsEveryVerbOnTheBoundContext(t *testing.T) {
	inner := &recordingVectorClient{calls: map[string]bool{}}
	c := &serviceVectorClient{
		VectorClient: inner,
		bind: func(ctx context.Context) (context.Context, error) {
			return context.WithValue(ctx, boundCtxKey{}, true), nil
		},
	}

	errs := callEveryServiceVectorVerb(context.Background(), c)
	for op, err := range errs {
		if err != nil {
			t.Errorf("%s: %v", op, err)
		}
		bound, called := inner.calls[op]
		if !called {
			t.Errorf("%s did not reach the inner client", op)
		} else if !bound {
			t.Errorf("%s reached the inner client without the service-principal context", op)
		}
	}
}

func TestServiceVectorClient_RefusesEveryVerbWhenTheBindFails(t *testing.T) {
	inner := &recordingVectorClient{calls: map[string]bool{}}
	bindErr := errors.New("no service principal")
	c := &serviceVectorClient{
		VectorClient: inner,
		bind: func(context.Context) (context.Context, error) {
			return nil, bindErr
		},
	}

	errs := callEveryServiceVectorVerb(context.Background(), c)
	for op, err := range errs {
		if !errors.Is(err, bindErr) {
			t.Errorf("%s = %v, want the bind error", op, err)
		}
	}
	if len(inner.calls) != 0 {
		t.Fatalf("a refused bind still reached the inner client: %v", inner.calls)
	}
}
