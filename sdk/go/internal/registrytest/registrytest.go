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

// Package registrytest is an in-memory OCI distribution server for the SDK's
// tests. It serves monolithic and chunked blob uploads and single-range blob
// reads, and refuses any request body above a per-request cap, as the
// registry exchange does.
package registrytest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// Server is an in-memory OCI distribution blob server.
type Server struct {
	maxBody int

	mu          sync.Mutex
	blobs       map[string][]byte
	uploads     map[string][]byte
	nextID      int
	maxReqBody  int
	maxRespBody int
	patches     int
	rangedGets  int
}

// New returns a Server that refuses request bodies above maxBody bytes.
func New(maxBody int) *Server {
	return &Server{maxBody: maxBody, blobs: map[string][]byte{}, uploads: map[string][]byte{}}
}

// Stats reports the largest request and response bodies served, the number
// of PATCH chunks accepted and the number of ranged GETs answered with 206.
func (s *Server) Stats() (maxReqBody, maxRespBody, patches, rangedGets int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxReqBody, s.maxRespBody, s.patches, s.rangedGets
}

// Blob returns the stored blob at digest.
func (s *Server) Blob(digest string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blobs[digest]
	return b, ok
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(s.maxBody)+1))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body) > s.maxBody {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(body) > s.maxReqBody {
		s.maxReqBody = len(body)
	}
	p := r.URL.Path
	if p == "/v2/" {
		w.WriteHeader(http.StatusOK)
		return
	}
	i := strings.Index(p, "/blobs/")
	if !strings.HasPrefix(p, "/v2/") || i < 0 {
		http.NotFound(w, r)
		return
	}
	name, rest := p[len("/v2/"):i], p[i+len("/blobs/"):]
	switch {
	case r.Method == http.MethodPost && rest == "uploads/":
		if d := r.URL.Query().Get("digest"); d != "" {
			s.commit(w, name, d, body)
			return
		}
		s.nextID++
		id := fmt.Sprintf("u%d", s.nextID)
		s.uploads[id] = []byte{}
		w.Header().Set("Location", "/v2/"+name+"/blobs/uploads/"+id)
		w.Header().Set("Docker-Upload-UUID", id)
		w.Header().Set("Range", "0-0")
		w.WriteHeader(http.StatusAccepted)
	case r.Method == http.MethodPatch && strings.HasPrefix(rest, "uploads/"):
		id := strings.TrimPrefix(rest, "uploads/")
		buf, ok := s.uploads[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if cr := r.Header.Get("Content-Range"); cr != "" {
			start, _, _ := strings.Cut(cr, "-")
			if n, err := strconv.Atoi(start); err != nil || n != len(buf) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
		}
		s.uploads[id] = append(buf, body...)
		s.patches++
		w.Header().Set("Location", "/v2/"+name+"/blobs/uploads/"+id)
		w.Header().Set("Docker-Upload-UUID", id)
		w.Header().Set("Range", fmt.Sprintf("0-%d", len(s.uploads[id])-1))
		w.WriteHeader(http.StatusAccepted)
	case r.Method == http.MethodPut && strings.HasPrefix(rest, "uploads/"):
		id := strings.TrimPrefix(rest, "uploads/")
		buf, ok := s.uploads[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		delete(s.uploads, id)
		s.commit(w, name, r.URL.Query().Get("digest"), append(buf, body...))
	case r.Method == http.MethodGet:
		data, ok := s.blobs[rest]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Docker-Content-Digest", rest)
		if start, end, ok := parseRange(r.Header.Get("Range")); ok && start < len(data) {
			if end < 0 || end >= len(data) {
				end = len(data) - 1
			}
			part := data[start : end+1]
			s.rangedGets++
			s.wrote(len(part))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(len(part)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(part)
			return
		}
		s.wrote(len(data))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) wrote(n int) {
	if n > s.maxRespBody {
		s.maxRespBody = n
	}
}

func (s *Server) commit(w http.ResponseWriter, name, digest string, content []byte) {
	if digest != digestOf(content) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.blobs[digest] = append([]byte(nil), content...)
	w.Header().Set("Location", "/v2/"+name+"/blobs/"+digest)
	w.Header().Set("Docker-Content-Digest", digest)
	w.WriteHeader(http.StatusCreated)
}

func parseRange(v string) (start, end int, ok bool) {
	spec, found := strings.CutPrefix(v, "bytes=")
	if !found {
		return 0, 0, false
	}
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	start, err := strconv.Atoi(a)
	if err != nil {
		return 0, 0, false
	}
	if b == "" {
		return start, -1, true
	}
	end, err = strconv.Atoi(b)
	if err != nil || end < start {
		return 0, 0, false
	}
	return start, end, true
}
