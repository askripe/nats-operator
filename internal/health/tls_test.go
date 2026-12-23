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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

func listenTLS(t *testing.T, serial int64, info bool, cfg *tls.Config) int {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				if info {
					_, _ = c.Write([]byte("INFO {\"tls_required\":true}\r\n"))
				}
				_ = tls.Server(c, cfg).Handshake()
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// TestTLSSerial covers both listeners of SECURITY-007: the client port sends INFO before TLS, the
// route port starts TLS at once and requires a client certificate the operator does not have.
func TestTLSSerial(t *testing.T) {
	for _, c := range []struct {
		name string
		info bool
		cfg  *tls.Config
	}{
		{"client port", true, &tls.Config{}},
		{"route port, TLS 1.3", false, &tls.Config{ClientAuth: tls.RequireAnyClientCert}},
		{"route port, TLS 1.2", false, &tls.Config{ClientAuth: tls.RequireAnyClientCert, MaxVersion: tls.VersionTLS12}},
	} {
		t.Run(c.name, func(t *testing.T) {
			port := listenTLS(t, 4711, c.info, c.cfg)
			got, err := NewHTTPSource().TLSSerial(context.Background(), "127.0.0.1", port, c.info)
			if err != nil || got.Int64() != 4711 {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

// TestTLSSerialIntegration reads the route certificate of a real NATS server when NATS_ROUTE_HOST is
// set; NATS_ROUTE_SERIAL is the expected serial number in hex.
func TestTLSSerialIntegration(t *testing.T) {
	host := os.Getenv("NATS_ROUTE_HOST")
	if host == "" {
		t.Skip("NATS_ROUTE_HOST not set")
	}
	port, _ := strconv.Atoi(os.Getenv("NATS_ROUTE_PORT"))
	got, err := NewHTTPSource().TLSSerial(context.Background(), host, port, false)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := new(big.Int).SetString(os.Getenv("NATS_ROUTE_SERIAL"), 16)
	if got.Cmp(want) != 0 {
		t.Fatalf("got %x, want %x", got, want)
	}
}
