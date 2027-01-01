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
