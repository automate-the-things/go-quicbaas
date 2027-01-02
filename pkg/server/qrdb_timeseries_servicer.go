package server

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jeremyhahn/go-qrdb/pkg/consistency"
	qrdbserver "github.com/jeremyhahn/go-qrdb/pkg/server"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/jeremyhahn/go-qrdb/pkg/tenant"
	"github.com/jeremyhahn/go-qrdb/pkg/timeseries"

	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// qrdbTimeSeriesSurface names the time-series surface in
// QRDBUserServiceUnavailableError.
const qrdbTimeSeriesSurface = "timeseries"

// qrdbVectorSurface names the vector surface in
// QRDBUserServiceUnavailableError.
const qrdbVectorSurface = "vector"

// qrdbScopedRegistry is one go-qrdb server's per-(tenant, database) service
// registry, remembered with the server it was built from.
type qrdbScopedRegistry struct {
	srv *qrdbserver.Server
	reg qrdbservice.Registry
}

// qrdbScopedRegistryHolder holds the embedded node's scoped service registry.
// go-qrdb's (*server.Server).ServiceRegistry builds a fresh registry on every
// call and asks callers that resolve repeatedly to hold one, so the holder
// caches it per go-qrdb server and rebuilds it when the node's server changes
// (a restart or an Unseal). It is go-qrdb's own nodeServiceRegistry pattern
// (sdk/go node/embedded_registry.go), which is unexported there.
//
// The registry is the only time-series and vector source: a shared-shard
// tenant is served through a namespaced, quota-checked servicer, exactly as
// go-qrdb's own transports do. The node's raw Services().TimeSeries and
// Services().Vector, which serve the shared shard unscoped, are never used.
type qrdbScopedRegistryHolder struct {
	s   *Server
	cur atomic.Pointer[qrdbScopedRegistry]
}

// current returns the cached registry of the node's current go-qrdb server.
// It fails closed with QRDBUserServiceUnavailableError naming surface while
// the node is absent, sealed (no server yet) or has no database registry.
func (h *qrdbScopedRegistryHolder) current(surface string) (qrdbservice.Registry, error) {
	unavailable := &QRDBUserServiceUnavailableError{Surface: surface}
	if h == nil || h.s == nil {
		return nil, unavailable
	}
	node := h.s.getQRDBNode()
	if node == nil {
		return nil, unavailable
	}
	srv := node.Server()
	if srv == nil {
		return nil, unavailable
	}
	if cached := h.cur.Load(); cached != nil && cached.srv == srv {
		return cached.reg, nil
	}
	reg := srv.ServiceRegistry()
	if reg == nil {
		return nil, unavailable
	}
	h.cur.Store(&qrdbScopedRegistry{srv: srv, reg: reg})
	return reg, nil
}

// timeSeriesService resolves the time-series servicer of one (tenant,
// database) scope through the registry.
func (h *qrdbScopedRegistryHolder) timeSeriesService(tenantID, db string) (timeseries.TimeSeriesServicer, error) {
	reg, err := h.current(qrdbTimeSeriesSurface)
	if err != nil {
		return nil, err
	}
	svc, err := reg.TimeSeriesService(tenantID, db)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, &QRDBUserServiceUnavailableError{Surface: qrdbTimeSeriesSurface}
	}
	return svc, nil
}

// vectorService resolves the vector servicer of one (tenant, database) scope
// through the registry. A populated node does not establish that the server
// is unsealed (a seal-disabled node can sit beside a sealed data-plane
// barrier, and an embedded call passes no transport gate), so it first
// consults the server's canonical seal state, as the DEK proxy does, and fails
// closed while that reports sealed.
func (h *qrdbScopedRegistryHolder) vectorService(tenantID, db string) (qrdbservice.VectorServicer, error) {
	if h == nil || h.s == nil || h.s.SealedWindowProbe().IsSealed() {
		return nil, &QRDBUserServiceUnavailableError{Surface: qrdbVectorSurface}
	}
	reg, err := h.current(qrdbVectorSurface)
	if err != nil {
		return nil, err
	}
	svc, err := reg.VectorService(tenantID, db)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		return nil, &QRDBUserServiceUnavailableError{Surface: qrdbVectorSurface}
	}
	return svc, nil
}

// qrdbTimeSeriesUnscopedError is returned by the time-series methods that
// carry no context (GetRetentionPolicy, ListMetrics): with no context there
// is no tenant or database to scope the call to, so it is refused rather
// than served from the shared shard. go-qrdb's embedded scoped adapter
// refuses the same two methods.
type qrdbTimeSeriesUnscopedError struct {
	// Method names the refused method.
	Method string
}

func (e *qrdbTimeSeriesUnscopedError) Error() string {
	return "timeseries: " + e.Method + " carries no context, so no tenant and database scope can be resolved; use its context-carrying form"
}

// QRDBTimeSeriesServicer returns a time-series servicer for the embedded
// transport composer. It resolves the caller's (tenant, database) scope from
// each call's context through the node's scoped service registry, so a
// servicer captured before Unseal comes online once the node is unsealed.
// An SDK tenant named with transport.ContextWithTenant is bound under
// go-qrdb's key before the scope resolves; an existing binding wins.
func (s *Server) QRDBTimeSeriesServicer() timeseries.TimeSeriesServicer {
	return newQRDBTimeSeriesServicerProxy(s)
}

// qrdbTimeSeriesServicerProxy resolves the scoped time-series servicer per
// call from the call's context (go-qrdb tenant.FromContext and
// tenant.DatabaseFromContext). It fails closed with
// QRDBUserServiceUnavailableError{Surface: "timeseries"} while the node is
// absent or sealed, and with qrdbTimeSeriesUnscopedError for the methods that
// carry no context. An SDK tenant named with transport.ContextWithTenant is
// bound under go-qrdb's key before the scope resolves; an existing binding
// wins.
type qrdbTimeSeriesServicerProxy struct {
	registry *qrdbScopedRegistryHolder
}

var _ timeseries.TimeSeriesServicer = (*qrdbTimeSeriesServicerProxy)(nil)

func newQRDBTimeSeriesServicerProxy(s *Server) *qrdbTimeSeriesServicerProxy {
	return &qrdbTimeSeriesServicerProxy{registry: &qrdbScopedRegistryHolder{s: s}}
}

func (p *qrdbTimeSeriesServicerProxy) servicer(ctx context.Context) (context.Context, timeseries.TimeSeriesServicer, error) {
	ctx = qrdbScopedCallContext(ctx)
	svc, err := p.registry.timeSeriesService(tenant.FromContext(ctx), tenant.DatabaseFromContext(ctx))
	return ctx, svc, err
}

// qrdbScopedCallContext binds the tenant an in-process SDK caller named
// with transport.ContextWithTenant under go-qrdb's central key, as the SDK's
// embedded transport does for its own services. A tenant already bound
// under the central key is kept. With neither, ctx is returned unchanged
// and the scope resolves as before.
func qrdbScopedCallContext(ctx context.Context) context.Context {
	if _, ok := tenantctx.Lookup(ctx); ok {
		return ctx
	}
	if id := sdktransport.TenantFromContext(ctx); id != "" {
		return tenantctx.WithTenant(ctx, id)
	}
	return ctx
}

// Write implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) Write(ctx context.Context, metric string, value float64, timestamp time.Time, tags map[string]string) error {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return err
	}
	return svc.Write(ctx, metric, value, timestamp, tags)
}

// WriteBatch implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) WriteBatch(ctx context.Context, points []timeseries.DataPoint) error {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return err
	}
	return svc.WriteBatch(ctx, points)
}

// Query implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) Query(ctx context.Context, metric string, start, end time.Time, opts ...timeseries.TSQueryOption) ([]timeseries.DataPoint, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.Query(ctx, metric, start, end, opts...)
}

// QueryWithConsistency implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) QueryWithConsistency(ctx context.Context, metric string, start, end time.Time, ropts consistency.ReadOptions, opts ...timeseries.TSQueryOption) ([]timeseries.DataPoint, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.QueryWithConsistency(ctx, metric, start, end, ropts, opts...)
}

// Aggregate implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) Aggregate(ctx context.Context, metric string, start, end time.Time, fn timeseries.AggFunc, interval time.Duration) ([]timeseries.AggResult, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.Aggregate(ctx, metric, start, end, fn, interval)
}

// AggregateWithConsistency implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) AggregateWithConsistency(ctx context.Context, metric string, start, end time.Time, fn timeseries.AggFunc, interval time.Duration, ropts consistency.ReadOptions) ([]timeseries.AggResult, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.AggregateWithConsistency(ctx, metric, start, end, fn, interval, ropts)
}

// WritePoint implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) WritePoint(ctx context.Context, point *timeseries.DataPoint) error {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return err
	}
	return svc.WritePoint(ctx, point)
}

// QueryRich implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) QueryRich(ctx context.Context, req *timeseries.QueryRequest) (*timeseries.QueryResult, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.QueryRich(ctx, req)
}

// QueryRichWithConsistency implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) QueryRichWithConsistency(ctx context.Context, req *timeseries.QueryRequest, ropts consistency.ReadOptions) (*timeseries.QueryResult, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.QueryRichWithConsistency(ctx, req, ropts)
}

// DeleteSeries implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) DeleteSeries(ctx context.Context, req *timeseries.DeleteRequest) error {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return err
	}
	return svc.DeleteSeries(ctx, req)
}

// GetRetentionPolicy implements timeseries.TimeSeriesServicer. It carries no
// context, so it always fails closed with qrdbTimeSeriesUnscopedError; the
// qrdb.v1 TSGetRetention RPC reads the policy through the scoped registry,
// and in-process callers use GetRetentionPolicyContext.
func (p *qrdbTimeSeriesServicerProxy) GetRetentionPolicy(string) (*timeseries.RetentionPolicy, error) {
	return nil, &qrdbTimeSeriesUnscopedError{Method: "GetRetentionPolicy"}
}

// SetRetentionPolicy implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) SetRetentionPolicy(ctx context.Context, metric string, policy *timeseries.RetentionPolicy) error {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return err
	}
	return svc.SetRetentionPolicy(ctx, metric, policy)
}

// ApplyRetention implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) ApplyRetention(ctx context.Context, metric string, cutoff time.Time) error {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return err
	}
	return svc.ApplyRetention(ctx, metric, cutoff)
}

// ListMetrics implements timeseries.TimeSeriesServicer. It carries no
// context, so it always fails closed with qrdbTimeSeriesUnscopedError; use
// ListMetricsWithConsistency or ListMetricsContext.
func (p *qrdbTimeSeriesServicerProxy) ListMetrics(string, int) ([]string, error) {
	return nil, &qrdbTimeSeriesUnscopedError{Method: "ListMetrics"}
}

// ListMetricsWithConsistency implements timeseries.TimeSeriesServicer.
func (p *qrdbTimeSeriesServicerProxy) ListMetricsWithConsistency(ctx context.Context, prefix string, limit int, ropts consistency.ReadOptions) ([]string, error) {
	ctx, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.ListMetricsWithConsistency(ctx, prefix, limit, ropts)
}

// GetRetentionPolicyContext reads a metric's retention policy in the scope
// resolved from ctx. It is the context-carrying form of GetRetentionPolicy,
// which the embedded qrdb transport uses so that an in-process caller reads
// the policy of its own database; a scope failure is returned unchanged.
func (p *qrdbTimeSeriesServicerProxy) GetRetentionPolicyContext(ctx context.Context, metric string) (*timeseries.RetentionPolicy, error) {
	_, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.GetRetentionPolicy(metric)
}

// ListMetricsContext lists metric names in the scope resolved from ctx. It is
// the context-carrying form of ListMetrics, which the embedded qrdb transport
// uses so that an in-process caller lists the metrics of its own database; a
// scope failure is returned unchanged.
func (p *qrdbTimeSeriesServicerProxy) ListMetricsContext(ctx context.Context, prefix string, limit int) ([]string, error) {
	_, svc, err := p.servicer(ctx)
	if err != nil {
		return nil, err
	}
	return svc.ListMetrics(prefix, limit)
}
