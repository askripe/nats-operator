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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
)

func specCR(replicas int32, js bool) *natsv1alpha1.NatsServerCluster {
	c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: "a", Generation: 4}}
	c.Spec.Replicas = replicas
	c.Spec.Version = natsv1alpha1.DefaultVersion
	c.Spec.JetStream.Enabled = js
	c.Spec.JetStream.Storage = natsv1alpha1.StorageFile
	return c
}

func okServer(pod string) ServerHealth {
	return ServerHealth{Pod: pod, Full: health.Result{Reachable: true, OK: true}, Meta: health.Result{Reachable: true, OK: true},
		Varz: &health.Varz{Version: natsv1alpha1.DefaultVersion, ConfigDigest: "d"}}
}

func readySTS(replicas int32) *appsv1.StatefulSet {
	s := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Generation: 2}}
	s.Spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{Partition: ptr.To(int32(0))}
	s.Status = appsv1.StatefulSetStatus{ObservedGeneration: 2, ReadyReplicas: replicas, UpdatedReplicas: replicas,
		CurrentRevision: "r1", UpdateRevision: "r1"}
	return s
}

func healthyObserved(replicas int32) Observed {
	o := Observed{StatefulSet: readySTS(replicas), ClientService: true, ReadAt: fixedNow}
	for i := 0; i < int(replicas); i++ {
		o.Servers = append(o.Servers, okServer("events-"+string(rune('0'+i))))
	}
	o.EndpointSlices = []discoveryv1.EndpointSlice{{
		Ports:     []discoveryv1.EndpointPort{{Name: ptr.To("nats")}},
		Endpoints: []discoveryv1.Endpoint{{Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}}},
	}}
	return o
}

var _ = Describe("Status conditions", func() {
	It("T-READINESS-002: seven condition types with the generation, lastTransitionTime kept", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, true)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		cr := getCR(ns, "events")
		var types []string
		for _, c := range cr.Status.Conditions {
			types = append(types, c.Type)
			Expect(c.ObservedGeneration).To(Equal(cr.Generation))
		}
		Expect(types).To(ConsistOf(CondReconciled, CondPodsReady, CondClientServiceAvailable, CondRolloutComplete,
			CondJetStreamAvailable, CondDegraded, CondReady))
		before := meta.FindStatusCondition(cr.Status.Conditions, CondPodsReady).LastTransitionTime
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(meta.FindStatusCondition(getCR(ns, "events").Status.Conditions, CondPodsReady).LastTransitionTime).To(Equal(before))

		By("without JetStream the condition is absent")
		ns2 := newNamespace()
		makeCR(ns2, "plain", 1, false)
		Expect(reconcileOnce(r, ns2, "plain")).To(Succeed())
		Expect(condition(ns2, "plain", CondJetStreamAvailable)).To(BeNil())
	})

	It("T-READINESS-003: conditions keep the old generation until the operator reconciles the new one", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, false)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		g := getCR(ns, "events").Generation
		cr := getCR(ns, "events")
		cr.Spec.Image = "nats:2.15.3"
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		for _, c := range getCR(ns, "events").Status.Conditions {
			Expect(c.ObservedGeneration).To(Equal(g))
		}
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		cr = getCR(ns, "events")
		Expect(cr.Status.ObservedGeneration).To(Equal(g + 1))
		for _, c := range cr.Status.Conditions {
			Expect(c.ObservedGeneration).To(Equal(g + 1))
		}
	})

	It("T-READINESS-003: the time of the health read alone is rewritten after 60 seconds, a change at once", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, true)
		r, _ := newReconciler(k8sClient)
		at := func(seconds int) *metav1.Condition {
			r.Now = func() time.Time { return fixedNow.Add(time.Duration(seconds) * time.Second) }
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
			return condition(ns, "events", CondDegraded)
		}
		Expect(at(0).Message).To(ContainSubstring("health read at 2026-12-21T10:00:00Z"))
		version := getCR(ns, "events").ResourceVersion
		Expect(at(59).Message).To(ContainSubstring("health read at 2026-12-21T10:00:00Z"))
		Expect(getCR(ns, "events").ResourceVersion).To(Equal(version))
		Expect(at(60).Message).To(ContainSubstring("health read at 2026-12-21T10:01:00Z"))
		r.Health = &fakeHealth{full: map[string]health.Result{"events-1": {Reachable: true, Error: "HTTP 503: not current"}}}
		Expect(at(65).Message).To(ContainSubstring("health read at 2026-12-21T10:01:05Z"))
	})

	It("T-READINESS-004: PodsReady counts ready replicas of the current StatefulSet generation", func() {
		cr := specCR(3, false)
		o := healthyObserved(3)
		Expect(PodsReadyCondition(cr, o).Status).To(Equal(metav1.ConditionTrue))
		o.StatefulSet.Status.ReadyReplicas = 2
		c := PodsReadyCondition(cr, o)
		Expect(c.Reason).To(Equal("PodsNotReady"))
		Expect(c.Message).To(Equal("2/3 pods ready"))
		o.StatefulSet.Status.ReadyReplicas = 3
		o.StatefulSet.Status.ObservedGeneration = 1
		Expect(PodsReadyCondition(cr, o).Status).To(Equal(metav1.ConditionFalse))
		o.PendingPVCs = []string{"js-events-1"}
		c = PodsReadyCondition(cr, o)
		Expect(c.Reason).To(Equal("StoragePending"))
		Expect(c.Message).To(ContainSubstring("js-events-1"))
	})

	It("T-READINESS-005: ClientServiceAvailable needs one ready endpoint for port nats", func() {
		cr := specCR(3, false)
		o := healthyObserved(3)
		Expect(ClientServiceCondition(cr, o).Status).To(Equal(metav1.ConditionTrue))
		o.EndpointSlices[0].Endpoints[0].Conditions.Ready = ptr.To(false)
		Expect(ClientServiceCondition(cr, o).Reason).To(Equal("NoReadyEndpoints"))
		o.EndpointSlices = nil
		Expect(ClientServiceCondition(cr, o).Reason).To(Equal("NoReadyEndpoints"))
	})

	It("T-READINESS-006: RolloutComplete needs the StatefulSet done and every server on the version", func() {
		cr := specCR(3, false)
		o := healthyObserved(3)
		v, _ := Versions(cr, o)
		Expect(RolloutCondition(cr, o, v).Status).To(Equal(metav1.ConditionTrue))
		o.Servers[1].Varz = &health.Varz{Version: "2.14.6"}
		v, _ = Versions(cr, o)
		c := RolloutCondition(cr, o, v)
		Expect(c.Reason).To(Equal("VersionMismatch"))
		Expect(c.Message).To(ContainSubstring("events-1 reports 2.14.6"))
		o = healthyObserved(3)
		o.StatefulSet.Status.UpdatedReplicas = 1
		o.StatefulSet.Status.UpdateRevision = "r2"
		Expect(RolloutCondition(cr, o, natsv1alpha1.DefaultVersion).Message).To(Equal("1/3 updated"))

		By("the message during a step names the server and the progress")
		o.Rollout = RolloutState{Reason: "RollingUpdate", Message: "replacing events-1"}
		Expect(RolloutCondition(cr, o, natsv1alpha1.DefaultVersion).Message).To(Equal("replacing events-1, 1/3 updated"))
		o.Rollout = RolloutState{Reason: "RolloutBlocked", Message: "server events-1 not ready"}
		Expect(RolloutCondition(cr, o, natsv1alpha1.DefaultVersion).Message).To(Equal("server events-1 not ready"))
	})

	It("T-READINESS-007: JetStreamAvailable is a majority of js-meta-only answers, independent of pods", func() {
		cr := specCR(3, true)
		o := healthyObserved(3)
		Expect(JetStreamCondition(cr, o).Status).To(Equal(metav1.ConditionTrue))
		o.Servers[0].Meta = health.Result{Reachable: true, Error: "HTTP 503: JetStream has no meta leader"}
		Expect(JetStreamCondition(cr, o).Status).To(Equal(metav1.ConditionTrue), "2 of 3 is a majority")
		o.Servers[1].Meta = health.Result{Reachable: true, Error: "HTTP 503: JetStream has no meta leader"}
		c := JetStreamCondition(cr, o)
		Expect(c.Reason).To(Equal("NoMetaQuorum"))
		Expect(c.Message).To(ContainSubstring("no meta leader"))
		Expect(c.Message).To(ContainSubstring("health read at 2026-12-21T10:00:00Z"))
		Expect(PodsReadyCondition(cr, o).Status).To(Equal(metav1.ConditionTrue), "pods ready does not help")
		o.Servers[1].Meta = health.Result{Error: "no such host"}
		o.Servers[2].Meta = health.Result{Error: "no such host"}
		c = JetStreamCondition(cr, o)
		Expect(c.Status).To(Equal(metav1.ConditionFalse))
		Expect(c.Reason).To(Equal("NoMetaQuorum"), "two pods are gone and the remaining server reports no meta leader")
		Expect(c.Message).To(ContainSubstring("events-2:8222 unreachable"))
		o.Servers[0].Meta = health.Result{Reachable: true, OK: true}
		Expect(JetStreamCondition(cr, o).Reason).To(Equal("HealthUnreachable"), "no server reports the loss of the leader")
		o.Servers[0].Meta = health.Result{Error: "dial tcp: i/o timeout"}
		Expect(JetStreamCondition(cr, o).Reason).To(Equal("HealthUnreachable"), "NETWORKING-009: no server can be read")
		Expect(JetStreamCondition(specCR(3, false), o)).To(BeNil())
		mem := specCR(1, true)
		mem.Spec.JetStream.Storage = natsv1alpha1.StorageMemory
		Expect(JetStreamCondition(mem, healthyObserved(1)).Message).To(ContainSubstring("does not survive a server restart"))
	})

	It("T-READINESS-008: Degraded names each failing server with the NATS error", func() {
		cr := specCR(3, true)
		o := healthyObserved(3)
		pr := PodsReadyCondition(cr, o)
		c := DegradedCondition(cr, o, pr)
		Expect(c.Status).To(Equal(metav1.ConditionFalse))
		Expect(c.Reason).To(Equal("AllHealthy"))
		o.Servers[2].Full = health.Result{Reachable: true, Error: "HTTP 503: JetStream stream 'A > ORDERS' is not current"}
		c = DegradedCondition(cr, o, pr)
		Expect(c.Status).To(Equal(metav1.ConditionTrue))
		Expect(c.Message).To(ContainSubstring("events-2: HTTP 503: JetStream stream 'A > ORDERS' is not current"))
		o = healthyObserved(3)
		o.SecretMissing = []string{"events-auth"}
		Expect(DegradedCondition(cr, o, pr).Message).To(ContainSubstring("events-auth"))
	})

	It("T-READINESS-009: Ready aggregates in the fixed order", func() {
		cr := specCR(3, true)
		t := func(typ string) metav1.Condition { return cond(typ, true, "OK", "ok", 4) }
		f := func(typ, reason string) metav1.Condition { return cond(typ, false, reason, "bad", 4) }
		all := []metav1.Condition{t(CondReconciled), t(CondPodsReady), t(CondClientServiceAvailable), t(CondRolloutComplete),
			t(CondJetStreamAvailable), f(CondDegraded, "AllHealthy")}
		Expect(ReadyCondition(cr, all).Status).To(Equal(metav1.ConditionTrue))
		withFail := func(i int, c metav1.Condition) []metav1.Condition {
			out := append([]metav1.Condition{}, all...)
			out[i] = c
			return out
		}
		Expect(ReadyCondition(cr, withFail(1, f(CondPodsReady, "PodsNotReady"))).Reason).To(Equal("PodsNotReady"))
		both := withFail(4, f(CondJetStreamAvailable, "NoMetaQuorum"))
		both[0] = f(CondReconciled, "NameConflict")
		Expect(ReadyCondition(cr, both).Reason).To(Equal("NameConflict"), "the first failing condition in order")
		Expect(ReadyCondition(cr, withFail(5, t(CondDegraded))).Reason).To(Equal("Degraded"))
		noJS := []metav1.Condition{t(CondReconciled), t(CondPodsReady), t(CondClientServiceAvailable), t(CondRolloutComplete), f(CondDegraded, "AllHealthy")}
		Expect(ReadyCondition(specCR(3, false), noJS).Status).To(Equal(metav1.ConditionTrue))
	})

	It("T-LIFECYCLE-005: status.version only when all servers agree, otherwise the map", func() {
		cr := specCR(3, false)
		o := healthyObserved(3)
		v, m := Versions(cr, o)
		Expect(v).To(Equal(natsv1alpha1.DefaultVersion))
		Expect(m).To(BeNil())
		o.Servers[0].Varz = &health.Varz{Version: "2.14.6"}
		v, m = Versions(cr, o)
		Expect(v).To(BeEmpty())
		Expect(m).To(HaveKeyWithValue("events-0", "2.14.6"))
		Expect(m).To(HaveKeyWithValue("events-1", natsv1alpha1.DefaultVersion))
	})

	It("LIFECYCLE-006 version paths block the rollout", func() {
		cr := specCR(3, false)
		cr.Status.Version = "2.15.3"
		cr.Spec.Version = "2.14.6"
		r, msg := versionPath(cr, nil)
		Expect(r).To(Equal("DowngradeNotAllowed"))
		Expect(msg).To(ContainSubstring("allowDowngrade"))
		cr.Spec.Rollout.AllowDowngrade = true
		r, _ = versionPath(cr, nil)
		Expect(r).To(BeEmpty())
		cr.Status.Version = "2.13.9"
		cr.Spec.Version = "2.15.3"
		r, _ = versionPath(cr, nil)
		Expect(r).To(Equal("UnsupportedUpgradePath"))
		cr.Status.Version = "2.14.6"
		r, _ = versionPath(cr, nil)
		Expect(r).To(BeEmpty())

		By("a server that does not answer does not switch the check off")
		on := func(versions ...string) []ServerHealth {
			var out []ServerHealth
			for i, v := range versions {
				s := ServerHealth{Pod: fmt.Sprintf("events-%d", i)}
				if v != "" {
					s.Varz = &health.Varz{Version: v}
				}
				out = append(out, s)
			}
			return out
		}
		cr.Status.Version = ""
		cr.Spec.Version = "2.14.6"
		cr.Spec.Rollout.AllowDowngrade = false
		r, msg = versionPath(cr, on("2.15.3", "", "2.15.3"))
		Expect(r).To(Equal("DowngradeNotAllowed"))
		Expect(msg).To(ContainSubstring("from 2.15.3 to 2.14.6"))
		r, _ = versionPath(cr, on("2.14.6", "2.14.6", "2.15.3"))
		Expect(r).To(BeEmpty(), "the revert of a half-finished upgrade is no downgrade")
		r, _ = versionPath(cr, on("", "", ""))
		Expect(r).To(BeEmpty(), "nothing is known")
		cr.Status.Versions = map[string]string{"events-0": "2.15.3", "events-1": "2.15.2"}
		r, _ = versionPath(cr, on("", "", ""))
		Expect(r).To(Equal("DowngradeNotAllowed"), "the last known versions count")
	})

	It("T-LIFECYCLE-002 and T-LIFECYCLE-006: force skips the precondition, which names everything that fails, but not the version path", func() {
		cr := specCR(3, true)
		Expect(precondition(cr)).To(Equal("PodsReady is not True; Degraded is not False; JetStreamAvailable is not True"))
		cr.Spec.Version = "2.14.6"
		cr.Spec.Rollout.Force = true
		live := readySTS(3)
		live.Annotations = map[string]string{AnnotationTemplateHash: "old"}
		servers := healthyObserved(3).Servers
		servers[1].Varz = nil
		st := Gate(cr, live, "new", nil, servers, fixedNow)
		Expect(st.Reason).To(Equal("DowngradeNotAllowed"))
		Expect(st.Partition).To(Equal(int32(3)))
		cr.Spec.Version = "2.15.2"
		st = Gate(cr, live, "new", nil, servers, fixedNow)
		Expect(st.Reason).To(Equal("RollingUpdate"))
		Expect(st.Partition).To(Equal(int32(2)))
	})

	It("LIFECYCLE-003 a StatefulSet status older than its spec does not complete a rollout step", func() {
		cr := specCR(3, true)
		cr.Spec.Rollout.StepTimeout = metav1.Duration{Duration: 600e9}
		live := readySTS(3)
		live.Generation = 3
		live.Spec.UpdateStrategy.RollingUpdate.Partition = ptr.To(int32(2))
		live.Annotations = map[string]string{AnnotationTemplateHash: "h", AnnotationStepStarted: "2026-12-10T09:14:00Z"}
		var pods []corev1.Pod
		for _, n := range []string{"events-0", "events-1", "events-2"} {
			pods = append(pods, corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: n, Labels: map[string]string{appsv1.ControllerRevisionHashLabelKey: "r1"}},
				Status:     corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}})
		}
		servers := []ServerHealth{okServer("events-0"), okServer("events-1"), okServer("events-2")}
		st := Gate(cr, live, "h", pods, servers, fixedNow)
		Expect(st.Partition).To(Equal(int32(2)), "the pods still run the previous revision")
		Expect(st.Reason).To(Equal("RollingUpdate"))

		live.Spec.UpdateStrategy.RollingUpdate.Partition = ptr.To(int32(0))
		c := RolloutCondition(cr, Observed{StatefulSet: live, Servers: servers}, natsv1alpha1.DefaultVersion)
		Expect(c.Status).To(Equal(metav1.ConditionFalse))
	})

	It("LIFECYCLE-003 gate lowers the partition only after the replaced server is ready, on the version and all healthy", func() {
		cr := specCR(3, false)
		cr.Spec.Rollout.StepTimeout = metav1.Duration{Duration: 600e9}
		live := readySTS(3)
		live.Annotations = map[string]string{AnnotationTemplateHash: "h", AnnotationStepStarted: fixedNow.Format("2006-01-02T15:04:05Z07:00")}
		live.Spec.UpdateStrategy.RollingUpdate.Partition = ptr.To(int32(2))
		live.Status.UpdateRevision = "r2"
		pod := func(i int, rev string, ready bool) corev1.Pod {
			p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "events-" + string(rune('0'+i)),
				Labels: map[string]string{appsv1.ControllerRevisionHashLabelKey: rev}}}
			s := corev1.ConditionFalse
			if ready {
				s = corev1.ConditionTrue
			}
			p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: s}}
			return p
		}
		servers := healthyObserved(3).Servers
		st := Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r1", true), pod(2, "r2", false)}, servers, fixedNow)
		Expect(st.Partition).To(Equal(int32(2)), "replaced server not ready")
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r1", true), pod(2, "r2", true)}, servers, fixedNow)
		Expect(st.Partition).To(Equal(int32(1)))
		servers[0].Full = health.Result{Reachable: true, Error: "HTTP 503"}
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r1", true), pod(2, "r2", true)}, servers, fixedNow)
		Expect(st.Partition).To(Equal(int32(2)), "another server not healthy")
		servers = healthyObserved(3).Servers
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", false), pod(1, "r1", true), pod(2, "r2", true)}, servers, fixedNow)
		Expect(st.Reason).To(Equal("RolloutBlocked"))
		Expect(st.Message).To(ContainSubstring("events-0"))
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r1", true), pod(2, "r2", false)}, servers, fixedNow.Add(11*60e9))
		Expect(st.Reason).To(Equal("RolloutBlocked"), "LIFECYCLE-004 step timeout")
		Expect(st.Partition).To(Equal(int32(2)))

		By("LIFECYCLE-004: a server that was already replaced fails during the next step")
		live.Spec.UpdateStrategy.RollingUpdate.Partition = ptr.To(int32(1))
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r2", false), pod(2, "r2", false)}, servers, fixedNow)
		Expect(st.Reason).To(Equal("RolloutBlocked"))
		Expect(st.Message).To(ContainSubstring("events-2"))
		Expect(st.Annotations[AnnotationStepStarted]).To(Equal(live.Annotations[AnnotationStepStarted]))
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r2", true)}, servers, fixedNow)
		Expect(st.Message).To(ContainSubstring("events-2"), "a pod that does not exist is not ready either")
		st = Gate(cr, live, "h", []corev1.Pod{pod(0, "r1", true), pod(1, "r2", true), pod(2, "r2", true)}, servers, fixedNow)
		Expect(st.Partition).To(Equal(int32(0)), "the rollout goes on by itself")
	})
})
