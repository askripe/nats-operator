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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

// combinations calls f with every combination of the fields that change which options nats.conf has.
func combinations(f func(name string, c *natsv1alpha1.NatsServerCluster)) {
	secret := func(n string) *natsv1alpha1.SecretRefHolder {
		return &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: n}}
	}
	fields := []func(*natsv1alpha1.NatsServerClusterSpec){
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.Listeners.Websocket.Enabled = true },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.Listeners.Leafnodes.Enabled = true },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS.Client = secret("client") },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS.Routes = secret("routes") },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS.CA = secret("ca") },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.Auth = secret("auth") },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.Advertise.ClientAdvertise = "nats.example.com:4222" },
		func(s *natsv1alpha1.NatsServerClusterSpec) { s.Advertise.ClientURLs = true },
	}
	for _, replicas := range []int32{1, 3, 5} {
		for _, storage := range []natsv1alpha1.StorageType{"", natsv1alpha1.StorageFile, natsv1alpha1.StorageMemory} {
			for bits := range 1 << len(fields) {
				c := cr("events", replicas)
				c.Spec.TLS = &natsv1alpha1.TLSSpec{}
				if storage != "" {
					c.Spec.JetStream.Enabled, c.Spec.JetStream.Storage = true, storage
				}
				for i, set := range fields {
					if bits&(1<<i) != 0 {
						set(&c.Spec)
					}
				}
				f(fmt.Sprintf("%d-%s-%03d", replicas, storage, bits), c)
			}
		}
	}
}

// T-NETWORKING-010: nats.conf has exactly the options of the contract, for every combination.
func TestNetworking010Options(t *testing.T) {
	option := regexp.MustCompile(`(?m)^([a-z_]+)[ :]`)
	n := 0
	combinations(func(name string, c *natsv1alpha1.NatsServerCluster) {
		n++
		s := c.Spec
		text := RenderConfig(c).Text
		want := []string{"server_name", "pid_file", "port", "http_port", "lame_duck_grace_period", "lame_duck_duration"}
		add := func(on bool, o string) {
			if on {
				want = append(want, o)
			}
		}
		add(s.JetStream.Enabled, "jetstream")
		add(s.Listeners.Websocket.Enabled, "websocket")
		add(s.Listeners.Leafnodes.Enabled, "leafnodes")
		add(s.Advertise.ClientAdvertise != "", "client_advertise")
		add(s.TLS.Client != nil, "tls")
		add(s.Auth != nil, "include")
		add(s.Replicas > 1, "cluster")
		var got []string
		for _, m := range option.FindAllStringSubmatch(text, -1) {
			got = append(got, m[1])
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: options %v, want %v", name, got, want)
		}

		blocks := 0
		if s.TLS.Client != nil {
			blocks++
			for _, l := range []bool{s.Listeners.Websocket.Enabled, s.Listeners.Leafnodes.Enabled} {
				if l {
					blocks++
				}
			}
		}
		if s.TLS.Routes != nil && s.Replicas > 1 {
			blocks++
		}
		ca := 0
		if s.TLS.CA != nil {
			ca = blocks
		}
		if strings.Count(text, "tls {") != blocks || strings.Count(text, "cert_file") != blocks || strings.Count(text, "key_file") != blocks ||
			strings.Count(text, "ca_file") != ca {
			t.Fatalf("%s: %d TLS blocks, %d with a CA expected in\n%s", name, blocks, ca, text)
		}
		if strings.Contains(text, "verify") {
			t.Fatalf("%s: clients are not asked for a certificate:\n%s", name, text)
		}
		if noTLS := s.Listeners.Websocket.Enabled && s.TLS.Client == nil; strings.Contains(text, "no_tls: true") != noTLS {
			t.Fatalf("%s: no_tls in\n%s", name, text)
		}
		file := "store_dir: \"/data\"\n  max_memory_store: 0\n  max_file_store: 10737418240\n"
		memory := "max_memory_store: 1073741824\n  max_file_store: 0\n"
		if strings.Contains(text, file) != (s.JetStream.Enabled && s.JetStream.Storage == natsv1alpha1.StorageFile) ||
			strings.Contains(text, memory) != (s.JetStream.Enabled && s.JetStream.Storage == natsv1alpha1.StorageMemory) {
			t.Fatalf("%s: jetstream limits in\n%s", name, text)
		}
	})
	if n != 3*3*256 {
		t.Fatalf("%d combinations", n)
	}
}

// T-NETWORKING-010: the mount paths of the files nats.conf names.
func TestNetworking010Paths(t *testing.T) {
	c := certCR(3)
	c.Spec.JetStream.Enabled = true
	c.Spec.Auth = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "auth"}}
	got := map[string]string{}
	for _, m := range container(sts(c), "nats").VolumeMounts {
		got[m.Name] = m.MountPath
	}
	for volume, path := range map[string]string{"config": "/etc/nats-config", "tls-client": "/etc/nats-certs/nats",
		"tls-routes": "/etc/nats-certs/cluster", "tls-ca": "/etc/nats-ca-cert", "auth": "/etc/nats-auth", "js": "/data"} {
		if got[volume] != path {
			t.Errorf("%s is mounted at %q, want %s", volume, got[volume], path)
		}
	}
}

// TestWriteSampleConfigs writes the configuration of every combination for a check with nats-server -t.
// It runs only when NATS_RENDER_DIR is set.
func TestWriteSampleConfigs(t *testing.T) {
	dir := os.Getenv("NATS_RENDER_DIR")
	if dir == "" {
		t.Skip("NATS_RENDER_DIR not set")
	}
	combinations(func(name string, c *natsv1alpha1.NatsServerCluster) {
		if err := os.WriteFile(filepath.Join(dir, name+".conf"), []byte(RenderConfig(c).Text), 0o644); err != nil {
			t.Fatal(err)
		}
	})
}
