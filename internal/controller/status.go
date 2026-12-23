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
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
)

// Condition types (READINESS-002).
const (
	CondReconciled             = "Reconciled"
	CondPodsReady              = "PodsReady"
	CondClientServiceAvailable = "ClientServiceAvailable"
	CondRolloutComplete        = "RolloutComplete"
	CondJetStreamAvailable     = "JetStreamAvailable"
	CondDegraded               = "Degraded"
	CondReady                  = "Ready"
)

// ServerHealth is what the operator read from one server in this reconcile.
type ServerHealth struct {
	Pod     string
	Full    health.Result
	Meta    health.Result
	Varz    *health.Varz
	VarzErr string
}

// Observed is the input of the status conditions.
type Observed struct {
	StatefulSet    *appsv1.StatefulSet
	PendingPVCs    []string
	EndpointSlices []discoveryv1.EndpointSlice
	ClientService  bool
	Servers        []ServerHealth
	ReadAt         time.Time
	SecretMissing  []string
	Rollout        RolloutState
}

func cond(t string, ok bool, reason, msg string, gen int64) metav1.Condition {
	s := metav1.ConditionFalse
	if ok {
		s = metav1.ConditionTrue
	}
	return metav1.Condition{Type: t, Status: s, Reason: reason, Message: msg, ObservedGeneration: gen}
}

// PodsReadyCondition implements READINESS-004 and the StoragePending case of STORAGE-008.
func PodsReadyCondition(cr *natsv1alpha1.NatsServerCluster, o Observed) metav1.Condition {
	g := cr.Generation
	if len(o.PendingPVCs) > 0 {
		return cond(CondPodsReady, false, "StoragePending", "PVC pending: "+strings.Join(o.PendingPVCs, ", "), g)
	}
	sts := o.StatefulSet
	desired := cr.Spec.Replicas
	if sts == nil {
		return cond(CondPodsReady, false, "PodsNotReady", fmt.Sprintf("0/%d pods ready", desired), g)
	}
	if sts.Status.ObservedGeneration == sts.Generation && sts.Status.ReadyReplicas == desired {
		return cond(CondPodsReady, true, "PodsReady", fmt.Sprintf("%d/%d pods ready", desired, desired), g)
	}
	return cond(CondPodsReady, false, "PodsNotReady", fmt.Sprintf("%d/%d pods ready", sts.Status.ReadyReplicas, desired), g)
}

// ClientServiceCondition implements READINESS-005.
func ClientServiceCondition(cr *natsv1alpha1.NatsServerCluster, o Observed) metav1.Condition {
	g := cr.Generation
	if o.ClientService {
		for _, s := range o.EndpointSlices {
			hasPort := false
			for _, p := range s.Ports {
				if p.Name != nil && *p.Name == "nats" {
					hasPort = true
				}
			}
			if !hasPort {
				continue
			}
			for _, e := range s.Endpoints {
				if e.Conditions.Ready != nil && *e.Conditions.Ready {
					return cond(CondClientServiceAvailable, true, "EndpointsReady", "client Service has ready endpoints", g)
				}
			}
		}
	}
	return cond(CondClientServiceAvailable, false, "NoReadyEndpoints", "client Service has no ready endpoint for port nats", g)
}

func stamp(o Observed) string {
	return "health read at " + o.ReadAt.UTC().Format(time.RFC3339)
}

// JetStreamCondition implements READINESS-007 and the memory note of STORAGE-004.
// It returns nil when JetStream is disabled.
func JetStreamCondition(cr *natsv1alpha1.NatsServerCluster, o Observed) *metav1.Condition {
	if !cr.Spec.JetStream.Enabled {
		return nil
	}
	g := cr.Generation
	need := int(cr.Spec.Replicas)/2 + 1
	ok, unreachable := 0, 0
	var failing []string
	for _, s := range o.Servers {
		switch {
		case s.Meta.OK:
			ok++
		case !s.Meta.Reachable:
			unreachable++
			failing = append(failing, fmt.Sprintf("%s:8222 unreachable: %s", s.Pod, s.Meta.Error))
		default:
			failing = append(failing, fmt.Sprintf("%s: %s", s.Pod, s.Meta.Error))
		}
	}
	note := ""
	if cr.Spec.JetStream.Storage == natsv1alpha1.StorageMemory {
		note = "; memory storage: stream data does not survive a server restart"
	}
	if ok >= need {
		c := cond(CondJetStreamAvailable, true, "MetaQuorum",
			fmt.Sprintf("%d/%d servers report the meta leader; %s%s", ok, cr.Spec.Replicas, stamp(o), note), g)
		return &c
	}
	reason := "NoMetaQuorum"
	if ok+unreachable == len(o.Servers) {
		reason = "HealthUnreachable"
	}
	sort.Strings(failing)
	c := cond(CondJetStreamAvailable, false, reason,
		fmt.Sprintf("%d/%d servers report the meta leader, %d needed: %s; %s%s", ok, cr.Spec.Replicas, need, strings.Join(failing, "; "), stamp(o), note), g)
	return &c
}

// DegradedCondition implements READINESS-008.
func DegradedCondition(cr *natsv1alpha1.NatsServerCluster, o Observed, podsReady metav1.Condition) metav1.Condition {
	g := cr.Generation
	var failing []string
	for _, s := range o.Servers {
		if !s.Full.OK {
			failing = append(failing, fmt.Sprintf("%s: %s", s.Pod, s.Full.Error))
		}
	}
	if len(o.Servers) < int(cr.Spec.Replicas) {
		failing = append(failing, fmt.Sprintf("%d/%d servers read", len(o.Servers), cr.Spec.Replicas))
	}
	sort.Strings(failing)
	if podsReady.Status != metav1.ConditionTrue {
		failing = append(failing, "PodsReady: "+podsReady.Message)
	}
	if o.StatefulSet != nil {
		for _, s := range o.SecretMissing {
			failing = append(failing, "referenced Secret missing: "+s)
		}
	}
	if len(failing) == 0 {
		return cond(CondDegraded, false, "AllHealthy", "every server answers full healthz; "+stamp(o), g)
	}
	return cond(CondDegraded, true, "ServersUnhealthy", strings.Join(failing, "; ")+"; "+stamp(o), g)
}

// Versions implements LIFECYCLE-005: one version when all servers agree, otherwise the map.
func Versions(cr *natsv1alpha1.NatsServerCluster, o Observed) (string, map[string]string) {
	m := map[string]string{}
	for _, s := range o.Servers {
		if s.Varz != nil {
			m[s.Pod] = s.Varz.Version
		}
	}
	if len(m) == int(cr.Spec.Replicas) {
		var v string
		same := true
		for _, x := range m {
			if v == "" {
				v = x
			} else if x != v {
				same = false
			}
		}
		if same {
			return v, nil
		}
	}
	if len(m) == 0 {
		return "", nil
	}
	return "", m
}

// RolloutCondition implements READINESS-006 with the blocked reasons of the rollout gate.
func RolloutCondition(cr *natsv1alpha1.NatsServerCluster, o Observed, version string) metav1.Condition {
	g := cr.Generation
	sts := o.StatefulSet
	if o.Rollout.Reason != "" {
		msg := o.Rollout.Message
		if o.Rollout.Reason == "RollingUpdate" && sts != nil {
			msg += fmt.Sprintf(", %d/%d updated", sts.Status.UpdatedReplicas, cr.Spec.Replicas)
		}
		return cond(CondRolloutComplete, false, o.Rollout.Reason, msg, g)
	}
	if sts == nil {
		return cond(CondRolloutComplete, false, "RollingUpdate", fmt.Sprintf("0/%d updated", cr.Spec.Replicas), g)
	}
	partition := int32(0)
	if sts.Spec.UpdateStrategy.RollingUpdate != nil && sts.Spec.UpdateStrategy.RollingUpdate.Partition != nil {
		partition = *sts.Spec.UpdateStrategy.RollingUpdate.Partition
	}
	stsDone := sts.Status.ObservedGeneration == sts.Generation && sts.Status.CurrentRevision == sts.Status.UpdateRevision &&
		sts.Status.UpdatedReplicas == cr.Spec.Replicas && partition == 0
	if stsDone && version == cr.Spec.Version {
		return cond(CondRolloutComplete, true, "RolloutComplete", "all servers run "+version, g)
	}
	if stsDone {
		var behind []string
		for _, s := range o.Servers {
			switch {
			case s.Varz == nil:
				behind = append(behind, fmt.Sprintf("%s: version unknown (%s)", s.Pod, s.VarzErr))
			case s.Varz.Version != cr.Spec.Version:
				behind = append(behind, fmt.Sprintf("%s reports %s", s.Pod, s.Varz.Version))
			}
		}
		if len(behind) > 0 {
			return cond(CondRolloutComplete, false, "VersionMismatch",
				fmt.Sprintf("want %s: %s", cr.Spec.Version, strings.Join(behind, "; ")), g)
		}
	}
	return cond(CondRolloutComplete, false, "RollingUpdate", fmt.Sprintf("%d/%d updated", sts.Status.UpdatedReplicas, cr.Spec.Replicas), g)
}

// ReadyCondition implements READINESS-009.
func ReadyCondition(cr *natsv1alpha1.NatsServerCluster, conds []metav1.Condition) metav1.Condition {
	g := cr.Generation
	by := map[string]metav1.Condition{}
	for _, c := range conds {
		by[c.Type] = c
	}
	for _, t := range []string{CondReconciled, CondPodsReady, CondClientServiceAvailable, CondRolloutComplete, CondJetStreamAvailable} {
		c, ok := by[t]
		if !ok {
			if t == CondJetStreamAvailable {
				continue
			}
			return cond(CondReady, false, t+"Missing", t+" not evaluated", g)
		}
		if c.Status != metav1.ConditionTrue {
			return cond(CondReady, false, c.Reason, t+": "+c.Message, g)
		}
	}
	if d, ok := by[CondDegraded]; !ok || d.Status != metav1.ConditionFalse {
		return cond(CondReady, false, "Degraded", "Degraded: "+d.Message, g)
	}
	return cond(CondReady, true, "Ready", "cluster ready", g)
}
