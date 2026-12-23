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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

// Files says which mounted files nats.conf names.
type Files struct {
	Client bool `json:"client,omitempty"`
	Routes bool `json:"routes,omitempty"`
	CA     bool `json:"ca,omitempty"`
	Auth   bool `json:"auth,omitempty"`
}

// Stage is the part of the spec nats.conf cannot follow at once (LIFECYCLE-016): the options that
// need a restart and the files of referenced Secrets. Everything else is taken from the CR.
type Stage struct {
	GracePeriod metav1.Duration          `json:"gracePeriod"`
	Duration    metav1.Duration          `json:"duration"`
	JetStream   bool                     `json:"jetstream,omitempty"`
	Storage     natsv1alpha1.StorageType `json:"storage,omitempty"`
	FileSize    resource.Quantity        `json:"fileSize"`
	MemorySize  resource.Quantity        `json:"memorySize"`
	Websocket   bool                     `json:"websocket,omitempty"`
	Leafnodes   bool                     `json:"leafnodes,omitempty"`
	ClientURLs  bool                     `json:"clientURLs,omitempty"`
	Replicas    int32                    `json:"replicas"`
	Files       Files                    `json:"files"`
}

// StageOf is the stage the spec asks for.
func StageOf(cr *natsv1alpha1.NatsServerCluster) Stage {
	s := cr.Spec
	refs := RefsOf(cr)
	return Stage{
		GracePeriod: s.LameDuck.GracePeriod, Duration: s.LameDuck.Duration,
		JetStream: s.JetStream.Enabled, Storage: s.JetStream.Storage,
		FileSize: s.JetStream.FileStore.Size, MemorySize: s.JetStream.MemoryStore.Size,
		Websocket: s.Listeners.Websocket.Enabled, Leafnodes: s.Listeners.Leafnodes.Enabled,
		ClientURLs: s.Advertise.ClientURLs, Replicas: s.Replicas,
		Files: Files{Client: refs.Client != "", Routes: refs.Routes != "", CA: refs.CA != "", Auth: refs.Auth != ""},
	}
}

// Render renders nats.conf for the CR at this stage. The number of servers is that of the CR, except
// that the cluster block appears and disappears with the stage, because it needs a restart.
func (s Stage) Render(cr *natsv1alpha1.NatsServerCluster) Config {
	e := cr.DeepCopy()
	e.Spec.LameDuck.GracePeriod, e.Spec.LameDuck.Duration = s.GracePeriod, s.Duration
	e.Spec.JetStream.Enabled, e.Spec.JetStream.Storage = s.JetStream, s.Storage
	e.Spec.JetStream.FileStore.Size, e.Spec.JetStream.MemoryStore.Size = s.FileSize, s.MemorySize
	e.Spec.Listeners.Websocket.Enabled, e.Spec.Listeners.Leafnodes.Enabled = s.Websocket, s.Leafnodes
	e.Spec.Advertise.ClientURLs = s.ClientURLs
	if (cr.Spec.Replicas > 1) != (s.Replicas > 1) {
		e.Spec.Replicas = s.Replicas
	}
	named := func(on bool) *natsv1alpha1.SecretRefHolder {
		if !on {
			return nil
		}
		return &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "mounted"}}
	}
	e.Spec.TLS = &natsv1alpha1.TLSSpec{Client: named(s.Files.Client), Routes: named(s.Files.Routes), CA: named(s.Files.CA)}
	e.Spec.Auth = named(s.Files.Auth)
	out := RenderConfig(e)
	out.Mounts = RefsOf(cr)
	return out
}
