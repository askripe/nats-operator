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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

// Annotations on the StatefulSet that carry the rollout state between reconciles.
const (
	AnnotationTemplateHash = "nats.askripe.github.io/template-hash"
	AnnotationStepStarted  = "nats.askripe.github.io/rollout-step-started"
	AnnotationPending      = "nats.askripe.github.io/rollout-pending"
	AnnotationForcedGen    = "nats.askripe.github.io/rollout-forced-generation"
)

// RolloutState is the decision of the rollout gate for this reconcile.
type RolloutState struct {
	Partition   int32
	Annotations map[string]string
	Reason      string
	Message     string
}

// TemplateHash hashes the pod template of a StatefulSet.
func TemplateHash(t corev1.PodTemplateSpec) string {
	b, _ := json.Marshal(t)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func ordinal(pod string) int {
	i := strings.LastIndex(pod, "-")
	n, err := strconv.Atoi(pod[i+1:])
	if err != nil {
		return -1
	}
	return n
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// precondition implements LIFECYCLE-002 on the conditions of the previous generation. It names every
// failing one.
func precondition(cr *natsv1alpha1.NatsServerCluster) string {
	is := func(t string, want metav1.ConditionStatus) bool {
		c := meta.FindStatusCondition(cr.Status.Conditions, t)
		return c != nil && c.Status == want
	}
	var failing []string
	if !is(CondPodsReady, metav1.ConditionTrue) {
		failing = append(failing, "PodsReady is not True")
	}
	if !is(CondDegraded, metav1.ConditionFalse) {
		failing = append(failing, "Degraded is not False")
	}
	if cr.Spec.JetStream.Enabled && !is(CondJetStreamAvailable, metav1.ConditionTrue) {
		failing = append(failing, "JetStreamAvailable is not True")
	}
	return strings.Join(failing, "; ")
}

// heldBySecret is the rollout state while the StatefulSet is not written because a referenced Secret
// is missing: a pending change is reported as RolloutBlocked (SECURITY-005).
func heldBySecret(cr *natsv1alpha1.NatsServerCluster, live *appsv1.StatefulSet, servers []ServerHealth, desiredHash string, missing []string) RolloutState {
	why := "referenced Secret or key not found: " + strings.Join(missing, ", ")
	if live.Annotations[AnnotationScaledFrom] != "" {
		return RolloutState{Reason: "PeerRemovalPending", Message: "the removal of servers waits: " + why}
	}
	liveHash := live.Annotations[AnnotationTemplateHash]
	u := live.Spec.UpdateStrategy.RollingUpdate
	started := u != nil && u.Partition != nil && *u.Partition > 0
	if (liveHash == "" || liveHash == desiredHash) && live.Annotations[AnnotationPending] != "true" && !started {
		return RolloutState{}
	}
	if reason, path := versionPath(cr, servers); reason != "" {
		return RolloutState{Reason: reason, Message: path}
	}
	return RolloutState{Reason: "RolloutBlocked", Message: "rollout held: " + why}
}

func minor(v string) (int, bool) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return 0, false
	}
	n, err := strconv.Atoi(parts[1])
	return n, err == nil
}

// reportedVersion is the lowest version the servers report now, or reported in the last reconcile
// when none answers. The lowest one makes the revert of a half-finished upgrade no downgrade.
func reportedVersion(cr *natsv1alpha1.NatsServerCluster, servers []ServerHealth) string {
	var all []string
	for _, s := range servers {
		if s.Varz != nil {
			all = append(all, s.Varz.Version)
		}
	}
	if len(all) == 0 && cr.Status.Version != "" {
		all = append(all, cr.Status.Version)
	}
	if len(all) == 0 {
		for _, v := range cr.Status.Versions {
			all = append(all, v)
		}
	}
	lowest := ""
	for _, v := range all {
		n, ok := minor(v)
		if !ok {
			continue
		}
		if m, _ := minor(lowest); lowest == "" || n < m {
			lowest = v
		}
	}
	return lowest
}

// versionPath implements the version paths of LIFECYCLE-006 relative to the lowest reported version.
func versionPath(cr *natsv1alpha1.NatsServerCluster, servers []ServerHealth) (string, string) {
	running := reportedVersion(cr, servers)
	cur, ok1 := minor(running)
	want, ok2 := minor(cr.Spec.Version)
	if !ok1 || !ok2 {
		return "", ""
	}
	switch {
	case want > cur+1:
		return "UnsupportedUpgradePath", fmt.Sprintf("upgrade from %s to %s skips a minor version", running, cr.Spec.Version)
	case want < cur && !cr.Spec.Rollout.AllowDowngrade:
		return "DowngradeNotAllowed", fmt.Sprintf("downgrade from %s to %s needs spec.rollout.allowDowngrade", running, cr.Spec.Version)
	}
	return "", ""
}

// Gate decides the StatefulSet partition (LIFECYCLE-002, LIFECYCLE-003, LIFECYCLE-004).
func Gate(cr *natsv1alpha1.NatsServerCluster, live *appsv1.StatefulSet, desiredHash string,
	pods []corev1.Pod, servers []ServerHealth, now time.Time) RolloutState {
	replicas := cr.Spec.Replicas
	keep := map[string]string{AnnotationTemplateHash: desiredHash}
	if live == nil {
		return RolloutState{Partition: 0, Annotations: keep}
	}
	liveHash := live.Annotations[AnnotationTemplateHash]
	partition := int32(0)
	if live.Spec.UpdateStrategy.RollingUpdate != nil && live.Spec.UpdateStrategy.RollingUpdate.Partition != nil {
		partition = *live.Spec.UpdateStrategy.RollingUpdate.Partition
	}

	start := func() RolloutState {
		a := map[string]string{AnnotationTemplateHash: desiredHash, AnnotationStepStarted: now.UTC().Format(time.RFC3339)}
		if cr.Spec.Rollout.Force {
			a[AnnotationForcedGen] = strconv.FormatInt(cr.Generation, 10)
		}
		return RolloutState{Partition: replicas - 1, Annotations: a, Reason: "RollingUpdate",
			Message: fmt.Sprintf("replacing %s-%d", cr.Name, replicas-1)}
	}
	forced := cr.Spec.Rollout.Force && live.Annotations[AnnotationForcedGen] != strconv.FormatInt(cr.Generation, 10)

	if liveHash != desiredHash || live.Annotations[AnnotationPending] == "true" {
		if liveHash == "" && live.Annotations[AnnotationPending] == "" {
			return RolloutState{Partition: partition, Annotations: keep}
		}
		if reason, why := versionPath(cr, servers); reason != "" {
			keep[AnnotationPending] = "true"
			return RolloutState{Partition: replicas, Annotations: keep, Reason: reason, Message: why}
		}
		if why := precondition(cr); why != "" && !forced {
			keep[AnnotationPending] = "true"
			return RolloutState{Partition: replicas, Annotations: keep, Reason: "RolloutBlocked",
				Message: "rollout not started: " + why}
		}
		return start()
	}

	// The revisions in the status describe the spec of the observed generation only.
	if live.Status.ObservedGeneration != live.Generation {
		if started, ok := live.Annotations[AnnotationStepStarted]; ok {
			keep[AnnotationStepStarted] = started
			return RolloutState{Partition: partition, Annotations: keep, Reason: "RollingUpdate",
				Message: fmt.Sprintf("replacing %s-%d", cr.Name, partition)}
		}
		return RolloutState{Partition: partition, Annotations: keep}
	}

	if partition == 0 && live.Status.CurrentRevision == live.Status.UpdateRevision {
		return RolloutState{Partition: 0, Annotations: keep}
	}

	keep[AnnotationStepStarted] = live.Annotations[AnnotationStepStarted]
	target := fmt.Sprintf("%s-%d", cr.Name, partition)
	var replaced *corev1.Pod
	for i := range pods {
		if pods[i].Name == target {
			replaced = &pods[i]
		}
	}
	healthy := map[string]ServerHealth{}
	for _, s := range servers {
		healthy[s.Pod] = s
	}
	ready := map[int]bool{}
	for i := range pods {
		ready[ordinal(pods[i].Name)] = podReady(&pods[i])
	}
	for o := range int(replicas) {
		if o != int(partition) && !ready[o] {
			// The next step waits for this server too; the rollout goes on when it is ready again.
			return RolloutState{Partition: partition, Annotations: keep, Reason: "RolloutBlocked",
				Message: fmt.Sprintf("server %s-%d became unavailable during the rollout", cr.Name, o)}
		}
	}
	stepDone := replaced != nil && podReady(replaced) &&
		replaced.Labels[appsv1.ControllerRevisionHashLabelKey] == live.Status.UpdateRevision
	if stepDone {
		s, ok := healthy[target]
		stepDone = ok && s.Varz != nil && s.Varz.Version == cr.Spec.Version
	}
	if stepDone {
		for _, s := range servers {
			if !s.Full.OK {
				stepDone = false
			}
		}
		stepDone = stepDone && len(servers) == int(replicas)
	}
	if stepDone {
		if partition == 0 {
			return RolloutState{Partition: 0, Annotations: map[string]string{AnnotationTemplateHash: desiredHash}}
		}
		keep[AnnotationStepStarted] = now.UTC().Format(time.RFC3339)
		return RolloutState{Partition: partition - 1, Annotations: keep, Reason: "RollingUpdate",
			Message: fmt.Sprintf("replacing %s-%d", cr.Name, partition-1)}
	}
	if started, err := time.Parse(time.RFC3339, keep[AnnotationStepStarted]); err == nil &&
		now.Sub(started) > cr.Spec.Rollout.StepTimeout.Duration {
		return RolloutState{Partition: partition, Annotations: keep, Reason: "RolloutBlocked",
			Message: fmt.Sprintf("server %s not ready and healthy within %s", target, cr.Spec.Rollout.StepTimeout.Duration)}
	}
	return RolloutState{Partition: partition, Annotations: keep, Reason: "RollingUpdate",
		Message: fmt.Sprintf("replacing %s", target)}
}
