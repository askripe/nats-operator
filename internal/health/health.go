/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package health reads the NATS monitoring endpoints of each server.
package health

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Timeout bounds every call to one server (READINESS-007, READINESS-008).
const Timeout = 5 * time.Second

const (
	// maxAnswer bounds the answers of /healthz, /varz and /jsz without streams.
	maxAnswer = 1 << 20
	// maxStreamsAnswer bounds one page of /jsz with stream details (LIFECYCLE-010).
	maxStreamsAnswer = 32 << 20
	// accountsPerPage is the page size of /jsz. NATS returns 1024 accounts when no limit is given.
	accountsPerPage = 256
)

// Result is the answer of one /healthz call.
type Result struct {
	// Reachable is false when no HTTP answer arrived.
	Reachable bool
	// OK is true for HTTP 200.
	OK bool
	// Error is the NATS error text or the transport error.
	Error string
}

// Varz holds the /varz fields the operator uses.
type Varz struct {
	Version      string `json:"version"`
	ConfigDigest string `json:"config_digest"`
	// ConfigLoadTime changes on every successful load or reload, not on a refused one.
	ConfigLoadTime string `json:"config_load_time"`
}

// Stream is one stream as /jsz reports it: its configured replicas and the servers holding them.
type Stream struct {
	// AccountID is unique, Account is the name for messages.
	AccountID string
	Account   string
	Name      string
	Replicas  int
	Servers   []string
}

// MetaGroup is the JetStream meta group as one server sees it.
type MetaGroup struct {
	Size  int
	Peers []string
}

// ErrDisabled is returned for a server that turned JetStream off, for example on a full volume. Its
// answer lists no streams and no meta group, which says nothing about either.
var ErrDisabled = errors.New("JetStream is disabled")

// Source reads one server. Host is the pod DNS name.
type Source interface {
	Healthz(ctx context.Context, host, query string) Result
	Varz(ctx context.Context, host string) (Varz, error)
	// Meta returns the JetStream meta group.
	Meta(ctx context.Context, host string) (MetaGroup, error)
	// Streams returns the streams of every account of the server.
	Streams(ctx context.Context, host string) ([]Stream, error)
	// TLSSerial returns the serial number of the leaf certificate presented on host:port.
	TLSSerial(ctx context.Context, host string, port int, infoFirst bool) (*big.Int, error)
}

// HTTPSource reads servers over HTTP on the monitor port.
type HTTPSource struct {
	MonitorPort int
	Client      *http.Client
}

// NewHTTPSource returns a source for the monitor port 8222.
func NewHTTPSource() *HTTPSource {
	return &HTTPSource{MonitorPort: 8222, Client: &http.Client{Timeout: Timeout}}
}

func (s *HTTPSource) get(ctx context.Context, host, path string, limit int64) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, strconv.Itoa(s.MonitorPort))+path, nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(body)) > limit {
		err = fmt.Errorf("the answer of %s exceeds %d MiB", strings.SplitN(path, "?", 2)[0], limit>>20)
	}
	return resp.StatusCode, body, err
}

// Healthz calls /healthz with the given query ("" for the full check).
func (s *HTTPSource) Healthz(ctx context.Context, host, query string) Result {
	path := "/healthz"
	if query != "" {
		path += "?" + query
	}
	code, body, err := s.get(ctx, host, path, maxAnswer)
	if err != nil {
		return Result{Error: err.Error()}
	}
	if code == http.StatusOK {
		return Result{Reachable: true, OK: true}
	}
	var e struct {
		Error string `json:"error"`
	}
	text := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		text = e.Error
	}
	return Result{Reachable: true, Error: fmt.Sprintf("HTTP %d: %s", code, text)}
}

// Varz reads /varz.
func (s *HTTPSource) Varz(ctx context.Context, host string) (Varz, error) {
	var v Varz
	code, body, err := s.get(ctx, host, "/varz", maxAnswer)
	if err != nil {
		return v, err
	}
	if code != http.StatusOK {
		return v, fmt.Errorf("varz HTTP %d", code)
	}
	return v, json.Unmarshal(body, &v)
}

// jsz holds the fields of /jsz the operator uses.
type jsz struct {
	Disabled bool `json:"disabled"`
	// Total is the number of accounts with JetStream, on every page.
	Total int `json:"total"`
	Meta  *struct {
		Size     int    `json:"cluster_size"`
		Leader   string `json:"leader"`
		Replicas []struct {
			Name string `json:"name"`
		} `json:"replicas"`
	} `json:"meta_cluster"`
	Accounts []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Streams []struct {
			Name   string `json:"name"`
			Config *struct {
				Replicas int `json:"num_replicas"`
			} `json:"config"`
			Cluster *struct {
				Leader   string `json:"leader"`
				Replicas []struct {
					Name string `json:"name"`
				} `json:"replicas"`
			} `json:"cluster"`
		} `json:"stream_detail"`
	} `json:"account_details"`
}

func (s *HTTPSource) jsz(ctx context.Context, host, query string, limit int64) (jsz, error) {
	var out jsz
	code, body, err := s.get(ctx, host, "/jsz"+query, limit)
	if err != nil {
		return out, err
	}
	if code != http.StatusOK {
		return out, fmt.Errorf("jsz HTTP %d", code)
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, err
	}
	if out.Disabled {
		return out, ErrDisabled
	}
	return out, nil
}

// Meta reads the meta group from /jsz without streams, so its size does not depend on them.
func (s *HTTPSource) Meta(ctx context.Context, host string) (MetaGroup, error) {
	raw, err := s.jsz(ctx, host, "", maxAnswer)
	if err != nil {
		return MetaGroup{}, err
	}
	if raw.Meta == nil || raw.Meta.Size == 0 {
		return MetaGroup{}, errors.New("the server reports no meta group")
	}
	out := MetaGroup{Size: raw.Meta.Size}
	add := func(n string) {
		if n != "" && !slices.Contains(out.Peers, n) {
			out.Peers = append(out.Peers, n)
		}
	}
	add(raw.Meta.Leader)
	for _, p := range raw.Meta.Replicas {
		add(p.Name)
	}
	return out, nil
}

// Streams reads /jsz page by page, because NATS returns a limited number of accounts per answer.
func (s *HTTPSource) Streams(ctx context.Context, host string) ([]Stream, error) {
	var out []Stream
	total := 0
	for offset := 0; offset == 0 || offset < total; offset += accountsPerPage {
		page, err := s.jsz(ctx, host, fmt.Sprintf("?accounts=true&streams=true&config=true&limit=%d&offset=%d", accountsPerPage, offset), maxStreamsAnswer)
		if err != nil {
			return nil, err
		}
		if offset == 0 {
			total = page.Total
		}
		if want := min(accountsPerPage, total-offset); page.Total != total || len(page.Accounts) != want {
			// Accounts are paged by position, so one that appears or goes shifts the others.
			return nil, errors.New("the accounts changed while /jsz was read")
		}
		for _, a := range page.Accounts {
			for _, st := range a.Streams {
				x := Stream{AccountID: a.ID, Account: a.Name, Name: st.Name, Replicas: 1}
				if st.Config != nil && st.Config.Replicas > 0 {
					x.Replicas = st.Config.Replicas
				}
				if st.Cluster != nil {
					if st.Cluster.Leader != "" {
						x.Servers = append(x.Servers, st.Cluster.Leader)
					}
					for _, p := range st.Cluster.Replicas {
						x.Servers = append(x.Servers, p.Name)
					}
				}
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// TLSSerial reads the leaf certificate a server presents on host:port. A NATS server first sends
// its INFO line in plain text and then upgrades the connection to TLS, so the INFO line is read
// before the handshake. The certificate is not verified: only its serial number is compared.
func (s *HTTPSource) TLSSerial(ctx context.Context, host string, port int, infoFirst bool) (*big.Int, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	defer func() { _ = raw.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	if infoFirst {
		line, err := bufio.NewReader(raw).ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading INFO from %s:%d: %w", host, port, err)
		}
		if !strings.HasPrefix(line, "INFO ") {
			return nil, fmt.Errorf("unexpected greeting from %s:%d", host, port)
		}
	}
	var serial *big.Int
	conn := tls.Client(raw, &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // only the serial number is read, nothing is sent
		ServerName:         host,
		VerifyPeerCertificate: func(certs [][]byte, _ [][]*x509.Certificate) error {
			if len(certs) == 0 {
				return nil
			}
			c, err := x509.ParseCertificate(certs[0])
			if err == nil {
				serial = c.SerialNumber
			}
			return err
		},
	})
	// The route listener asks for a client certificate and refuses the operator after it has
	// presented its own, so a failed handshake can still give the serial number.
	err = conn.HandshakeContext(ctx)
	if serial != nil {
		return serial, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("no certificate from %s:%d", host, port)
}
