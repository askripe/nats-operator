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
	"os"
	"testing"
	"time"
)

// TestRemoveServerIntegration runs against a real NATS cluster when NATS_REMOVE_URL is set:
// NATS_REMOVE_URL is a client URL, NATS_REMOVE_MONITOR the monitor host of a remaining server,
// NATS_REMOVE_PEER the stopped server to remove. For a tls:// URL, NATS_REMOVE_CERT is the
// server certificate and NATS_REMOVE_OTHER_CERT a different certificate that must be refused.
func TestRemoveServerIntegration(t *testing.T) {
	url := os.Getenv("NATS_REMOVE_URL")
	if url == "" {
		t.Skip("NATS_REMOVE_URL not set")
	}
	monitor, peer := os.Getenv("NATS_REMOVE_MONITOR"), os.Getenv("NATS_REMOVE_PEER")
	var pinned, other []byte
	if p := os.Getenv("NATS_REMOVE_CERT"); p != "" {
		var err error
		if pinned, err = os.ReadFile(p); err != nil {
			t.Fatal(err)
		}
		if other, err = os.ReadFile(os.Getenv("NATS_REMOVE_OTHER_CERT")); err != nil {
			t.Fatal(err)
		}
	}
	src := NewHTTPSource()
	before, err := src.Meta(context.Background(), monitor)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("before: size %d peers %v", before.Size, before.Peers)
	if other != nil {
		err := (NATSRemover{}).RemoveServer(context.Background(), url, "admin", "s3cret", peer, other)
		if !errors.Is(err, ErrCertificateMismatch) {
			t.Fatalf("a different certificate must be refused before login, got %v", err)
		}
		t.Logf("different certificate refused: %v", err)
	}
	if err := (NATSRemover{}).RemoveServer(context.Background(), url, "admin", "wrong", peer, pinned); err == nil {
		t.Fatal("a wrong password must fail")
	}
	if err := (NATSRemover{}).RemoveServer(context.Background(), url, "admin", "s3cret", peer, pinned); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		after, err := src.Meta(context.Background(), monitor)
		if err == nil && after.Size == before.Size-1 {
			t.Logf("after: size %d peers %v", after.Size, after.Peers)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("meta size did not drop: %+v %v", after, err)
		}
		time.Sleep(time.Second)
	}
}
