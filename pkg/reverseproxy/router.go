package reverseproxy

import (
	"net"
	"net/http/httputil"
	"net/netip"
	"sort"
	"strings"
)

// CompiledRoute is an immutable, compiled route: its configuration (with
// auth defaults merged), its backend pool, its shared reverse proxy, and its
// metrics counters. Instances are shared across requests and never mutated
// after compilation.
type CompiledRoute struct {
	cfg     RouteConfig
	pool    *compiledPool
	rp      *httputil.ReverseProxy
	metrics *routeMetrics
	// clientRanges is cfg.ClientRanges, parsed.
	clientRanges []netip.Prefix
}

// Config returns a copy of the route configuration with auth defaults merged.
func (cr *CompiledRoute) Config() RouteConfig { return cr.cfg }

// hostRoutes holds the routes for one host, sorted by descending path prefix
// length so the longest prefix wins.
type hostRoutes struct {
	routes []*CompiledRoute
	// tenant is the one every route of the host names, or empty.
	tenant string
}

func (hr *hostRoutes) match(path string) *CompiledRoute {
	for _, cr := range hr.routes {
		if matchPrefix(path, cr.cfg.PathPrefix) {
			return cr
		}
	}
	return nil
}

// routeTable is the immutable compiled routing table. A new table is built on
// every Reload and published through an atomic pointer, so matching is
// lock-free.
type routeTable struct {
	hosts    map[string]*hostRoutes
	wildcard *hostRoutes
}

// match resolves the route for a request host and path. The host may carry a
// port, which is stripped, and matching is case-insensitive. Exact-host
// routes are consulted before wildcard routes, and a host of a tenant has no
// others: a wildcard route belongs to no tenant. It returns nil when no route
// matches, and for every path with a dot segment: a backend may resolve it to
// a path of another route.
func (t *routeTable) match(host, path string) *CompiledRoute {
	if hasDotSegment(path) {
		return nil
	}
	h := normalizeHost(host)
	if hr, ok := t.hosts[h]; ok {
		if cr := hr.match(path); cr != nil {
			return cr
		}
		if hr.tenant != "" {
			return nil
		}
	}
	if t.wildcard != nil {
		return t.wildcard.match(path)
	}
	return nil
}

// buildRouteTable groups compiled routes by host and sorts each host's routes
// by descending path prefix length. Routes with no Hosts entries are treated
// as wildcard routes.
func buildRouteTable(routes []*CompiledRoute) *routeTable {
	t := &routeTable{hosts: make(map[string]*hostRoutes)}
	for _, cr := range routes {
		hosts := cr.cfg.Hosts
		if len(hosts) == 0 {
			hosts = []string{WildcardHost}
		}
		for _, h := range hosts {
			h = routeHost(h)
			if h == WildcardHost {
				if t.wildcard == nil {
					t.wildcard = &hostRoutes{}
				}
				t.wildcard.routes = append(t.wildcard.routes, cr)
				continue
			}
			hr := t.hosts[h]
			if hr == nil {
				hr = &hostRoutes{tenant: cr.cfg.Tenant}
				t.hosts[h] = hr
			}
			hr.routes = append(hr.routes, cr)
		}
	}
	for _, hr := range t.hosts {
		sortByPrefixLen(hr.routes)
	}
	if t.wildcard != nil {
		sortByPrefixLen(t.wildcard.routes)
	}
	return t
}

func sortByPrefixLen(routes []*CompiledRoute) {
	sort.SliceStable(routes, func(i, j int) bool {
		return len(routes[i].cfg.PathPrefix) > len(routes[j].cfg.PathPrefix)
	})
}

// routeHost returns the form in which the table keeps a host of a route: lower
// case and without a final dot.
func routeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// normalizeHost strips an optional port and the final dot of a fully qualified
// name, and lowercases the host. Already
// lowercase hosts without a port incur no allocation.
func normalizeHost(host string) string {
	if strings.IndexByte(host, ':') >= 0 {
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	return routeHost(host)
}

// matchPrefix reports whether path falls under prefix on a path-segment
// boundary: "/api" matches "/api" and "/api/v1" but not "/apiary". A prefix
// that ends in "/" matches every path below it.
func matchPrefix(path, prefix string) bool {
	if prefix == "/" {
		return true
	}
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	return len(path) == len(prefix) || prefix[len(prefix)-1] == '/' || path[len(prefix)] == '/'
}

// hasDotSegment reports whether a segment of path is "." or "..".
func hasDotSegment(path string) bool {
	for {
		_, rest, found := strings.Cut(path, "/.")
		if !found {
			return false
		}
		after := strings.TrimPrefix(rest, ".")
		if after == "" || after[0] == '/' {
			return true
		}
		path = rest
	}
}
