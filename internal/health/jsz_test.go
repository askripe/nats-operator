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

package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func serve(t *testing.T, h http.HandlerFunc) *HTTPSource {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	s := NewHTTPSource()
	if s.MonitorPort, err = strconv.Atoi(port); err != nil {
		t.Fatal(err)
	}
	return s
}

// accounts answers /jsz like a server with n accounts of one stream each: sorted by name, with the
// limit of 1024 when none is asked for.
func accounts(n func() int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		total := n()
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit == 0 {
			limit = 1024
		}
		var details []string
		for i := offset; i < min(total, offset+limit); i++ {
			details = append(details, fmt.Sprintf(`{"id":"A%05d","name":"same","stream_detail":[{"name":"S","config":{"num_replicas":3},
				"cluster":{"leader":"events-0","replicas":[{"name":"events-1"},{"name":"events-2"}]}}]}`, i))
		}
		_, _ = fmt.Fprintf(w, `{"total":%d,"account_details":[%s]}`, total, strings.Join(details, ","))
	}
}

// T-LIFECYCLE-010: every account is read, also above the default limit of NATS.
func TestStreamsReadsEveryAccount(t *testing.T) {
	for _, n := range []int{0, 1, accountsPerPage, accountsPerPage + 1, 1500} {
		got, err := serve(t, accounts(func() int { return n })).Streams(context.Background(), "127.0.0.1")
		if err != nil || len(got) != n {
			t.Fatalf("%d accounts: %d streams, %v", n, len(got), err)
		}
		ids := map[string]bool{}
		for _, s := range got {
			ids[s.AccountID] = true
			if s.Replicas != 3 || !slices.Equal(s.Servers, []string{"events-0", "events-1", "events-2"}) {
				t.Fatalf("stream: %+v", s)
			}
		}
		if len(ids) != n {
			t.Fatalf("%d accounts read, want %d", len(ids), n)
		}
	}
}

// T-LIFECYCLE-010: an incomplete answer is an error, never an empty list.
func TestStreamsIncomplete(t *testing.T) {
	calls := 0
	_, err := serve(t, accounts(func() int { calls++; return 600 - calls })).Streams(context.Background(), "127.0.0.1")
	if err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Fatalf("accounts changed between pages: %v", err)
	}

	big := strings.Repeat("x", 1<<20)
	size := maxStreamsAnswer>>20 + 1
	s := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"total":1,"account_details":[{"id":"`)
		for range size {
			_, _ = fmt.Fprint(w, big)
		}
		_, _ = fmt.Fprint(w, `"}]}`)
	})
	if _, err := s.Streams(context.Background(), "127.0.0.1"); err == nil || err.Error() != "the answer of /jsz exceeds 32 MiB" {
		t.Fatalf("large answer: %v", err)
	}
	size = 20
	if _, err := s.Streams(context.Background(), "127.0.0.1"); err != nil {
		t.Fatalf("20 MiB are read: %v", err)
	}
}

// T-LIFECYCLE-010: a server with JetStream disabled or without a meta group is an error for both reads.
func TestJetStreamDisabled(t *testing.T) {
	off := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"disabled":true,"total":0,"streams":0}`)
	})
	if _, err := off.Streams(context.Background(), "127.0.0.1"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("streams: %v", err)
	}
	if _, err := off.Meta(context.Background(), "127.0.0.1"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("meta: %v", err)
	}
	none := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"total":1}`) })
	if _, err := none.Meta(context.Background(), "127.0.0.1"); err == nil {
		t.Fatal("no meta group must be an error")
	}
	ok := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("the meta group is read without streams, got %q", r.URL.RawQuery)
		}
		_, _ = fmt.Fprint(w, `{"meta_cluster":{"cluster_size":3,"leader":"events-1","replicas":[{"name":"events-0"},{"name":"events-2"}]}}`)
	})
	if m, err := ok.Meta(context.Background(), "127.0.0.1"); err != nil || m.Size != 3 || !slices.Equal(m.Peers, []string{"events-1", "events-0", "events-2"}) {
		t.Fatalf("meta: %+v %v", m, err)
	}
}

// TestStreamsIntegration reads a real NATS server when NATS_STREAMS_MONITOR names its host:
// NATS_STREAMS_WANT is the expected number of streams, or "disabled".
func TestStreamsIntegration(t *testing.T) {
	host, want := os.Getenv("NATS_STREAMS_MONITOR"), os.Getenv("NATS_STREAMS_WANT")
	if host == "" {
		t.Skip("NATS_STREAMS_MONITOR not set")
	}
	got, err := NewHTTPSource().Streams(context.Background(), host)
	if want == "disabled" {
		if !errors.Is(err, ErrDisabled) {
			t.Fatalf("got %d streams, %v", len(got), err)
		}
		return
	}
	if err != nil || strconv.Itoa(len(got)) != want {
		t.Fatalf("got %d streams, want %s, %v", len(got), want, err)
	}
	t.Logf("%d streams, the last one %+v", len(got), got[len(got)-1])
}
