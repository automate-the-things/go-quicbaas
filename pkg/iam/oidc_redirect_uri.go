package iam

import (
	"strconv"
	"strings"
)

// redirectURIMatches reports whether a requested redirect URI matches a
// registered one. Matching is exact string comparison, except that a
// registered http redirect URI on the loopback IP literal 127.0.0.1 or [::1]
// matches a request that differs from it only in the port: native apps bind
// an ephemeral port at request time (draft-ietf-oauth-v2-1-18 §2.3.1,
// §8.4.2). The exception does not cover localhost or any other host name.
func redirectURIMatches(registered, requested string) bool {
	if registered == requested {
		return true
	}
	registeredWithoutPort, ok := loopbackRedirectURIWithoutPort(registered)
	if !ok {
		return false
	}
	requestedWithoutPort, ok := loopbackRedirectURIWithoutPort(requested)
	return ok && registeredWithoutPort == requestedWithoutPort
}

// loopbackRedirectURIWithoutPort returns raw with its port removed when raw is
// an http URI on the loopback IP literal 127.0.0.1 or [::1]. It cuts the port
// out of the text and never parses and prints the URI again: that would
// normalize other parts too, and two different URIs would compare equal.
func loopbackRedirectURIWithoutPort(raw string) (string, bool) {
	for _, origin := range []string{"http://127.0.0.1", "http://[::1]"} {
		if len(raw) < len(origin) || !strings.EqualFold(raw[:len(origin)], origin) {
			continue
		}
		rest := raw[len(origin):]
		if port, ok := strings.CutPrefix(rest, ":"); ok {
			end := strings.IndexAny(port, "/?")
			if end < 0 {
				end = len(port)
			}
			if _, err := strconv.ParseUint(port[:end], 10, 16); err != nil {
				return "", false
			}
			rest = port[end:]
		}
		// Anything else after the address, such as more host characters or an
		// "@" that makes the address the user information, is another host.
		if rest != "" && rest[0] != '/' && rest[0] != '?' {
			return "", false
		}
		return raw[:len(origin)] + rest, true
	}
	return "", false
}

// redirectURIRegistered reports whether requested matches any of the client's
// registered redirect URIs.
func redirectURIRegistered(registered []string, requested string) bool {
	for _, uri := range registered {
		if redirectURIMatches(uri, requested) {
			return true
		}
	}
	return false
}
