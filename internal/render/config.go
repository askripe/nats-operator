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

package render

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

// Config is the rendered nats.conf split by how a change reaches running servers.
type Config struct {
	// Text is the whole nats.conf.
	Text string
	// Restart is the input of the restart hash: the options whose change needs a server
	// restart (LIFECYCLE-016), plus whether the cluster listener exists at all.
	Restart string
	// Mounts are the Secrets the pod template mounts. While a reference is added or removed they
	// differ from the files Text names (LIFECYCLE-016).
	Mounts Refs
}

type writer struct{ b strings.Builder }

func (w *writer) line(indent int, format string, args ...any) {
	w.b.WriteString(strings.Repeat("  ", indent))
	fmt.Fprintf(&w.b, format, args...)
	w.b.WriteString("\n")
}

func tlsBlock(w *writer, indent int, dir string, ca bool) {
	w.line(indent, "tls {")
	w.line(indent+1, "cert_file: %q", dir+"/tls.crt")
	w.line(indent+1, "key_file: %q", dir+"/tls.key")
	if ca {
		w.line(indent+1, "ca_file: %q", DirTLSCA+"/ca.crt")
	}
	w.line(indent, "}")
}

// RenderConfig renders nats.conf for the CR.
func RenderConfig(cr *natsv1alpha1.NatsServerCluster) Config {
	s := cr.Spec
	eff := EffectiveTLS(cr)
	hasCA := eff.CA != ""
	clientTLS := eff.Client != ""
	routeTLS := eff.Routes != ""

	restart := &writer{}
	restart.line(0, "server_name: $SERVER_NAME")
	restart.line(0, "pid_file: %q", PIDFile)
	restart.line(0, "port: %d", PortClient)
	restart.line(0, "http_port: %d", PortMonitor)
	restart.line(0, "lame_duck_grace_period: %q", s.LameDuck.GracePeriod.Duration.String())
	restart.line(0, "lame_duck_duration: %q", s.LameDuck.Duration.Duration.String())
	if s.JetStream.Enabled {
		restart.line(0, "jetstream {")
		if s.JetStream.Storage == natsv1alpha1.StorageMemory {
			restart.line(1, "max_memory_store: %d", s.JetStream.MemoryStore.Size.Value())
			restart.line(1, "max_file_store: 0")
		} else {
			restart.line(1, "store_dir: %q", DirData)
			restart.line(1, "max_memory_store: 0")
			restart.line(1, "max_file_store: %d", s.JetStream.FileStore.Size.Value())
		}
		restart.line(0, "}")
	}
	if s.Listeners.Websocket.Enabled {
		restart.line(0, "websocket {")
		restart.line(1, "port: %d", PortWebsocket)
		if clientTLS {
			tlsBlock(restart, 1, DirTLSClient, hasCA)
		} else {
			restart.line(1, "no_tls: true")
		}
		restart.line(0, "}")
	}
	if s.Listeners.Leafnodes.Enabled {
		restart.line(0, "leafnodes {")
		restart.line(1, "port: %d", PortLeafnodes)
		restart.line(1, "no_advertise: true")
		if clientTLS {
			tlsBlock(restart, 1, DirTLSClient, hasCA)
		}
		restart.line(0, "}")
	}

	reload := &writer{}
	if s.Advertise.ClientAdvertise != "" {
		reload.line(0, "client_advertise: %q", s.Advertise.ClientAdvertise)
	}
	if clientTLS {
		tlsBlock(reload, 0, DirTLSClient, hasCA)
	}
	if s.Auth != nil {
		reload.line(0, "include ../%s/auth.conf", strings.TrimPrefix(DirAuth, "/etc/"))
	}
	if s.Replicas > 1 {
		proto := "nats"
		if routeTLS {
			proto = "tls"
		}
		reload.line(0, "cluster {")
		reload.line(1, "name: %q", cr.Name)
		reload.line(1, "port: %d", PortCluster)
		reload.line(1, "no_advertise: %t", !s.Advertise.ClientURLs)
		reload.line(1, "routes: [")
		for i := 0; i < int(s.Replicas); i++ {
			reload.line(2, "%s://%s.%s:%d", proto, PodName(cr, i), HeadlessServiceName(cr), PortCluster)
		}
		reload.line(1, "]")
		if routeTLS {
			tlsBlock(reload, 1, DirTLSRoutes, hasCA)
		}
		reload.line(0, "}")
	}

	restartKey := restart.b.String()
	if s.Replicas > 1 {
		restartKey += fmt.Sprintf("cluster listener %q port %d\n", cr.Name, PortCluster)
	}
	// A server accepts a reload of no_advertise but sends the addresses to clients only after a
	// restart. The key names only the non-default value, so that default clusters keep their hash.
	if s.Replicas > 1 && s.Advertise.ClientURLs {
		restartKey += "cluster no_advertise false\n"
	}
	return Config{
		Text:    restart.b.String() + reload.b.String(),
		Restart: restartKey,
		Mounts:  RefsOf(cr),
	}
}

// RestartHash is the pod template annotation value: the hash of the options that need a restart.
func RestartHash(c Config) string {
	sum := sha256.Sum256([]byte(c.Restart))
	return hex.EncodeToString(sum[:])
}
