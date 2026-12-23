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

package controller

import (
	"encoding/json"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/render"
)

// Annotations on the ConfigMap that carry the state of a configuration change (RECONCILIATION-011).
const (
	annConfigStage   = "nats.askripe.github.io/config-stage"
	annConfigInput   = "nats.askripe.github.io/config-input"
	annConfigBefore  = "nats.askripe.github.io/config-before"
	annConfigPend    = "nats.askripe.github.io/config-pending"
	annAppliedInput  = "nats.askripe.github.io/config-applied-input"
	annAppliedConfig = "nats.askripe.github.io/config-applied-digests"
	annCAInput       = "nats.askripe.github.io/ca-input"
	annCABefore      = "nats.askripe.github.io/ca-before"
	annCAPend        = "nats.askripe.github.io/ca-pending"
)

// configSeen is what a server reported about the configuration it runs.
type configSeen struct {
	Digest string `json:"digest"`
	Loaded string `json:"loaded"`
}

type seenConfigs map[string]configSeen

func parseSeen(s string) seenConfigs {
	m := seenConfigs{}
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

func (m seenConfigs) String() string {
	b, _ := json.Marshal(m)
	return string(b)
}

// update returns what the servers report now; a server that does not answer keeps its last record.
func (m seenConfigs) update(servers []ServerHealth) seenConfigs {
	out := seenConfigs{}
	for _, s := range servers {
		if s.Varz != nil {
			out[s.Pod] = configSeen{Digest: s.Varz.ConfigDigest, Loaded: s.Varz.ConfigLoadTime}
		} else if old, ok := m[s.Pod]; ok {
			out[s.Pod] = old
		}
	}
	return out
}

// loaded reports whether every server has a new config_digest or loaded its configuration again
// since this record. A server without a record was not running then.
func (m seenConfigs) loaded(servers []ServerHealth) bool {
	for _, s := range servers {
		old, ok := m[s.Pod]
		if !ok {
			continue
		}
		if s.Varz == nil || (s.Varz.ConfigDigest == old.Digest && s.Varz.ConfigLoadTime == old.Loaded) {
			return false
		}
	}
	return true
}

// configDigests returns the config_digest of every server as JSON, and false when a server did not
// report one. Digests are compared per server only: server_name is part of the parsed configuration,
// so they differ between servers with the same nats.conf.
func configDigests(servers []ServerHealth, replicas int32) (string, bool) {
	if len(servers) != int(replicas) {
		return "", false
	}
	m := map[string]string{}
	for _, s := range servers {
		if s.Varz == nil || s.Varz.ConfigDigest == "" {
			return "", false
		}
		m[s.Pod] = s.Varz.ConfigDigest
	}
	b, _ := json.Marshal(m)
	return string(b), true
}

// change tracks one content that the servers load: nats.conf with auth.conf, or the CA.
type change struct{ input, pending, before string }

// next writes the state after this reconcile into out and reports whether servers still have to load
// the content. rewritten says that the operator writes a new nats.conf in this reconcile, so no
// server can have loaded it yet. A changed Secret may already be loaded, also while no operator was
// running, so the servers are then compared with the record of the last reconcile before the change.
func (c change) next(out, live map[string]string, input string, rewritten bool, servers []ServerHealth, all bool, done func() bool) bool {
	changed := live[c.input] != input
	pending := live[c.input] != "" && (changed || live[c.pending] == "true")
	before := parseSeen(live[c.before])
	if pending && changed && (rewritten || live[c.pending] == "true" || len(before) == 0) {
		before = before.update(servers)
	}
	if pending && all && (done() || before.loaded(servers)) {
		pending = false
	}
	if !pending {
		before = before.update(servers)
	}
	out[c.input], out[c.before] = input, before.String()
	if pending {
		out[c.pending] = "true"
	}
	return pending
}

// configAnnotations tracks a change of nats.conf or auth.conf on the ConfigMap (LIFECYCLE-016). live
// holds the annotations of the existing ConfigMap, nil when there is none.
func configAnnotations(live map[string]string, input string, rewritten bool, servers []ServerHealth, replicas int32) map[string]string {
	out := map[string]string{}
	for _, k := range []string{annAppliedInput, annAppliedConfig} {
		if v, ok := live[k]; ok {
			out[k] = v
		}
	}
	digests, all := configDigests(servers, replicas)
	returned := func() bool { return live[annAppliedInput] == input && live[annAppliedConfig] == digests }
	pending := change{annConfigInput, annConfigPend, annConfigBefore}.next(out, live, input, rewritten, servers, all, returned)
	if !pending && all {
		out[annAppliedInput], out[annAppliedConfig] = input, digests
	}
	return out
}

// caAnnotations tracks a change of ca.crt the same way (SECURITY-007) and reports whether servers
// still have to load it. The digest of a server does not cover the content of the file, so only a new
// load time shows it. With known false the Secret could not be read and the state is kept.
func caAnnotations(out, live map[string]string, input string, known bool, servers []ServerHealth, replicas int32) bool {
	if !known {
		for _, k := range []string{annCAInput, annCAPend, annCABefore} {
			if v, ok := live[k]; ok {
				out[k] = v
			}
		}
		return live[annCAPend] == "true"
	}
	_, all := configDigests(servers, replicas)
	return change{annCAInput, annCAPend, annCABefore}.next(out, live, input, false, servers, all, func() bool { return false })
}

// configPlan says what nats.conf may contain and what the pod template mounts in this reconcile.
type configPlan struct {
	// next may be written when the rollout that applies it may run, held until then.
	next, held render.Stage
	mounts     render.Refs
}

// planConfig orders a change of nats.conf and of the mounted Secrets (LIFECYCLE-016): a new file is
// named only after every server mounts it, and a volume is dropped only after every server runs a
// configuration that does not name its file.
func planConfig(cr *natsv1alpha1.NatsServerCluster, live map[string]string, sts *appsv1.StatefulSet, pods []corev1.Pod, servers []ServerHealth) configPlan {
	want := render.StageOf(cr)
	plan := configPlan{next: want, held: want, mounts: render.RefsOf(cr)}
	if sts == nil || live == nil {
		return plan
	}
	have := want
	if s := live[annConfigStage]; s != "" {
		// A fresh value: false fields are left out of the annotation.
		var written render.Stage
		if json.Unmarshal([]byte(s), &written) == nil {
			have = written
		}
	}
	unloaded := configAnnotations(live, live[annConfigInput], false, servers, cr.Spec.Replicas)[annConfigPend] == "true"
	mounted := mountedSecrets(sts.Spec.Template.Spec.Volumes)
	file := func(want, have bool, volume string, mount *string) bool {
		if want {
			return have || mountedByAll(cr, pods, volume)
		}
		if have || unloaded {
			*mount = mounted[volume]
		}
		return false
	}
	files := render.Files{
		Client: file(want.Files.Client, have.Files.Client, render.VolumeTLSClient, &plan.mounts.Client),
		Routes: file(want.Files.Routes, have.Files.Routes, render.VolumeTLSRoutes, &plan.mounts.Routes),
		CA:     file(want.Files.CA, have.Files.CA, render.VolumeTLSCA, &plan.mounts.CA),
		Auth:   file(want.Files.Auth, have.Files.Auth, render.VolumeAuth, &plan.mounts.Auth),
	}
	plan.next.Files = files
	plan.held = have
	plan.held.Files = files
	if plan.held.Render(cr).Restart != have.Render(cr).Restart {
		// The blocks of the optional listeners name the client certificate and the CA.
		plan.held.Files.Client, plan.held.Files.CA = have.Files.Client, have.Files.CA
	}
	return plan
}

// mountedSecrets maps volume names to the names of their Secrets.
func mountedSecrets(volumes []corev1.Volume) map[string]string {
	out := map[string]string{}
	for _, v := range volumes {
		if v.Secret != nil {
			out[v.Name] = v.Secret.SecretName
		}
	}
	return out
}

// mountedByAll reports whether the pod of every server is ready and has the volume.
func mountedByAll(cr *natsv1alpha1.NatsServerCluster, pods []corev1.Pod, volume string) bool {
	n := int32(0)
	for i := range pods {
		p := &pods[i]
		if o := ordinal(p.Name); o < 0 || o >= int(cr.Spec.Replicas) || !p.DeletionTimestamp.IsZero() || !podReady(p) {
			continue
		}
		if _, ok := mountedSecrets(p.Spec.Volumes)[volume]; ok {
			n++
		}
	}
	return n == cr.Spec.Replicas
}

// stageMessage says what the written nats.conf still waits for, "" when it is what the spec asks for.
func stageMessage(cr *natsv1alpha1.NatsServerCluster, written render.Stage) string {
	want := render.StageOf(cr)
	if written.Render(cr).Text == want.Render(cr).Text {
		return ""
	}
	f, w := written.Files, want.Files
	if (w.Client && !f.Client) || (w.Routes && !f.Routes) || (w.CA && !f.CA) || (w.Auth && !f.Auth) {
		return "nats.conf waits until every server mounts the files of the added Secrets"
	}
	return "options that need a restart wait for the start of the rollout"
}
