package iam

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	sdktransport "github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// ErrFederationDestinationRefused is returned (wrapped) when a federation
// request would connect to an address the outbound destination policy
// refuses: loopback, private, link-local, shared (CGNAT), multicast,
// unspecified and other reserved ranges. The issuer URL of an identity
// provider is chosen by a tenant administrator, so every request federation
// sends (discovery, token exchange, userinfo, JWKS and every redirect of any
// of them) connects only to a public address.
var ErrFederationDestinationRefused = errors.New("federation: outbound destination refused")

// federationReservedPrefixes lists the reserved ranges the net.IP predicates
// used by federationAddrAllowed do not already cover.
var federationReservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // shared address space (CGNAT)
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, including broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64: may translate to any IPv4 address
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("100::/64"),        // discard-only
}

// federationAddrAllowed reports whether a federation request may connect to
// addr. It is the outbound destination policy, applied to the resolved
// address of every connection.
func federationAddrAllowed(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, p := range federationReservedPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// federationDialControl returns a net.Dialer Control function that refuses a
// connection unless allow accepts its resolved address. Control runs after
// name resolution, on the exact address the socket is about to connect to,
// so a host name that resolves (or re-resolves) to a refused address cannot
// pass the check.
func federationDialControl(allow func(netip.AddrPort) bool) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: unparseable address %q", ErrFederationDestinationRefused, address)
		}
		ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
		if !allow(ap) {
			return fmt.Errorf("%w: %s", ErrFederationDestinationRefused, ap.Addr())
		}
		return nil
	}
}

// newFederationHTTPClient returns the HTTP client federation uses by default.
// Every connection it makes, including those of redirects and of endpoints
// a discovery document names, goes through the outbound destination policy.
// It uses no proxy: a proxy would make the connection-time check apply to
// the proxy instead of the destination.
func newFederationHTTPClient() *http.Client {
	return newFederationHTTPClientWithPolicy(func(ap netip.AddrPort) bool {
		return federationAddrAllowed(ap.Addr())
	})
}

// newFederationHTTPClientWithPolicy builds the guarded client around allow.
// It speaks TLS 1.3 only and reports a provider without TLS 1.3 as a
// *sdktransport.PeerTLSVersionError.
func newFederationHTTPClientWithPolicy(allow func(netip.AddrPort) bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   federationDialControl(allow),
	}
	transport := &http.Transport{
		Proxy:                 nil,
		TLSClientConfig:       sdktransport.TLS13ClientConfig(nil),
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{Transport: sdktransport.RefuseBelowTLS13(transport), Timeout: 30 * time.Second}
}
