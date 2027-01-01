package reverseproxy

import "net/netip"

// parseClientRanges parses the client ranges of a route. An IPv4-mapped IPv6
// range is refused: a client's address is compared in its IPv4 form, so the
// range would hold no client.
func parseClientRanges(ranges []string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0, len(ranges))
	for _, r := range ranges {
		p, err := netip.ParsePrefix(r)
		if err != nil || p.Addr().Is4In6() {
			return nil, ErrInvalidClientRange
		}
		prefixes = append(prefixes, p)
	}
	return prefixes, nil
}

// admits reports whether the route is open to the client at remoteAddr, an
// address with a port. A route with a tenant and no ranges is open to nobody;
// one without either is open to everybody. An address that cannot be parsed is
// in no range.
func (cr *CompiledRoute) admits(remoteAddr string) bool {
	if cr.cfg.Tenant == "" && len(cr.clientRanges) == 0 {
		return true
	}
	client, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	// A prefix holds no address with a zone.
	addr := client.Addr().Unmap().WithZone("")
	for _, p := range cr.clientRanges {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
