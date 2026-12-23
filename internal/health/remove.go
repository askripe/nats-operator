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
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"github.com/nats-io/nats.go"
)

// PeerRemover removes a server from the JetStream meta group (LIFECYCLE-010).
type PeerRemover interface {
	// RemoveServer sends the removal as a user of the $SYS account. For a tls:// URL, pinnedCert
	// is the PEM certificate the server must present; without a match no credentials are sent.
	RemoveServer(ctx context.Context, url, user, password, server string, pinnedCert []byte) error
}

// NATSRemover sends $JS.API.SERVER.REMOVE as a user of the $SYS account.
type NATSRemover struct{}

// ErrCertificateMismatch is returned when the server does not present the pinned certificate.
var ErrCertificateMismatch = errors.New("server certificate does not match tls.crt of the client TLS Secret")

func leafDER(pemBytes []byte) ([]byte, error) {
	b, _ := pem.Decode(pemBytes)
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, errors.New("no PEM certificate in tls.crt")
	}
	return b.Bytes, nil
}

// pinnedTLS accepts exactly the leaf certificate in pinnedCert. The chain and the name are not
// checked: the operator compares the certificate itself (DECISION-16).
func pinnedTLS(pinnedCert []byte) (*tls.Config, error) {
	want, err := leafDER(pinnedCert)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // replaced by the exact comparison below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || !bytes.Equal(cs.PeerCertificates[0].Raw, want) {
				return ErrCertificateMismatch
			}
			return nil
		},
	}, nil
}

// RemoveServer connects to url with the $SYS credentials and removes server from the meta group.
func (NATSRemover) RemoveServer(ctx context.Context, url, user, password, server string, pinnedCert []byte) error {
	opts := []nats.Option{nats.UserInfo(user, password), nats.Timeout(Timeout), nats.Name("nats-operator"),
		nats.NoReconnect()}
	if strings.HasPrefix(url, "tls://") {
		cfg, err := pinnedTLS(pinnedCert)
		if err != nil {
			return err
		}
		opts = append(opts, nats.Secure(cfg))
	}
	nc, err := nats.Connect(url, opts...)
	if err != nil {
		return err
	}
	defer nc.Close()
	body, _ := json.Marshal(map[string]string{"peer": server})
	rctx, cancel := context.WithTimeout(ctx, 2*Timeout)
	defer cancel()
	msg, err := nc.RequestWithContext(rctx, "$JS.API.SERVER.REMOVE", body)
	if err != nil {
		return err
	}
	var resp struct {
		Success bool `json:"success"`
		Error   *struct {
			Code        int    `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	}
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return fmt.Errorf("removing %s: %d %s", server, resp.Error.Code, resp.Error.Description)
	}
	if !resp.Success {
		return errors.New("removing " + server + ": no success in response")
	}
	return nil
}
