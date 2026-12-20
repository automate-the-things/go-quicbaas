// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package workerimage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
)

// DefaultNPMRegistryURL is the public npm registry.
const DefaultNPMRegistryURL = "https://registry.npmjs.org"

// maxRegistryResponse bounds one registry answer. A package's "latest"
// document is a few kilobytes; anything past this is not one.
const maxRegistryResponse = 1 << 20

// defaultRegistryTimeout bounds one registry request when the caller's
// context carries no deadline of its own.
const defaultRegistryTimeout = 30 * time.Second

// maxRegistryRedirects is net/http's default redirect limit, kept when the
// caller's client has no CheckRedirect of its own.
const maxRegistryRedirects = 10

// errTooManyRedirects stops a redirect chain at maxRegistryRedirects hops.
var errTooManyRedirects = errors.New("stopped after 10 redirects")

// VersionSource answers what the latest published version of a package is.
type VersionSource interface {
	Latest(ctx context.Context, pkg string) (string, error)
}

// NPMRegistry reads the latest versions of npm packages.
type NPMRegistry struct {
	baseURL string
	client  *http.Client
}

// NewNPMRegistry returns a registry client for baseURL, which must be an
// absolute https URL: the versions it reads become image tags and build
// arguments, so they are never read over plaintext. A nil client takes one
// with a bounded timeout. The registry uses a shallow copy of client whose
// CheckRedirect refuses, with an error wrapping errInsecureRedirect, any redirect to a URL
// that is not https before it is sent, then defers to client's own
// CheckRedirect (nil is net/http's default of 10 hops) and checks the URL
// again after it, since that callback may change it. client itself is never
// modified.
func NewNPMRegistry(baseURL string, client *http.Client) (*NPMRegistry, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	// Hostname, not Host: "https://:443" has a Host of ":443" and no host.
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return nil, &InvalidConfigError{Field: "npm_registry_url", Message: "must be an absolute https URL"}
	}
	if client == nil {
		client = &http.Client{Timeout: defaultRegistryTimeout}
	}
	c := *client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = redirectLocationGuard{base: base}
	previous := client.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := checkHTTPS(req.URL); err != nil {
			return err
		}
		if previous != nil {
			if err := previous(req, via); err != nil {
				return err
			}
			// The caller's callback may change req.URL: check the URL that is sent.
			return checkHTTPS(req.URL)
		}
		if len(via) >= maxRegistryRedirects {
			return errTooManyRedirects
		}
		return nil
	}
	return &NPMRegistry{baseURL: strings.TrimRight(parsed.String(), "/"), client: &c}, nil
}

// redirectLocationGuard refuses a redirect whose Location header does not
// parse, before net/http reads it: net/http's own error quotes the header,
// which may carry a user, a password or a token, and that error would reach
// the caller's logs. A Location that parses goes on to CheckRedirect.
type redirectLocationGuard struct {
	base http.RoundTripper
}

// RoundTrip implements http.RoundTripper.
func (g redirectLocationGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := g.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if loc := resp.Header.Get("Location"); loc != "" {
			// The same resolution net/http's client makes of the header.
			if _, perr := req.URL.Parse(loc); perr != nil {
				_ = resp.Body.Close()
				return nil, errMalformedRedirect
			}
		}
	}
	return resp, nil
}

// checkHTTPS refuses a redirect URL that is not https. The error keeps only
// the scheme, never the URL.
func checkHTTPS(u *url.URL) error {
	if u == nil {
		return &insecureRedirectError{}
	}
	if u.Scheme != "https" {
		return &insecureRedirectError{Scheme: u.Scheme}
	}
	return nil
}

// withoutURL drops the *url.Error net/http wraps around a request error,
// whose text carries the request or redirect URL, and keeps its cause.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// npmLatestDocument is the part of GET /<package>/latest this reads.
type npmLatestDocument struct {
	Version string `json:"version"`
}

// Latest returns the version the registry's "latest" dist-tag names.
//
// The answer is validated before it is returned: it becomes part of an image
// tag and a build argument, so it is only ever [0-9A-Za-z.-].
func (r *NPMRegistry) Latest(ctx context.Context, pkg string) (string, error) {
	if strings.TrimSpace(pkg) == "" {
		return "", &InvalidConfigError{Field: "package", Message: "cannot be empty"}
	}
	endpoint := r.baseURL + "/" + escapePackage(pkg) + "/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", &RegistryError{Package: pkg, Cause: withoutURL(err)}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return "", &RegistryError{Package: pkg, Cause: withoutURL(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", &RegistryError{Package: pkg, Status: resp.StatusCode}
	}
	var doc npmLatestDocument
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxRegistryResponse)).Decode(&doc); err != nil {
		return "", &RegistryError{Package: pkg, Cause: err}
	}
	if err := softwarefactoryworker.ValidateVersion(pkg, doc.Version); err != nil {
		return "", &RegistryError{Package: pkg, Cause: err}
	}
	return doc.Version, nil
}

// escapePackage encodes a scoped package name the way the registry routes it:
// "@scope/name" is ONE path segment, "@scope%2Fname".
func escapePackage(pkg string) string {
	return url.PathEscape(pkg)
}

// LatestAgents reads every agent CLI's latest version.
func LatestAgents(ctx context.Context, source VersionSource) (softwarefactoryworker.Agents, error) {
	claude, err := source.Latest(ctx, softwarefactoryworker.ClaudeCodePackage)
	if err != nil {
		return softwarefactoryworker.Agents{}, err
	}
	codex, err := source.Latest(ctx, softwarefactoryworker.CodexPackage)
	if err != nil {
		return softwarefactoryworker.Agents{}, err
	}
	gemini, err := source.Latest(ctx, softwarefactoryworker.GeminiPackage)
	if err != nil {
		return softwarefactoryworker.Agents{}, err
	}
	return softwarefactoryworker.Agents{ClaudeCode: claude, Codex: codex, Gemini: gemini}, nil
}
