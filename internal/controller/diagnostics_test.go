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
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

func scrape() string {
	w := httptest.NewRecorder()
	promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return w.Body.String()
}

func eventsWith(all []string, reason string) int {
	n := 0
	for _, e := range all {
		if strings.Contains(e, " "+reason+" ") {
			n++
		}
	}
	return n
}

var _ = Describe("Diagnostics and transitions", func() {
	It("T-LIFECYCLE-006: a minor downgrade without allowDowngrade keeps every pod, then T-LIFECYCLE-017: RolloutBlocked gives one Event", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, false)
		r, rec := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(getCR(ns, "events").Status.Version).To(Equal(natsv1alpha1.DefaultVersion))

		cr := getCR(ns, "events")
		cr.Spec.Version = "2.14.6"
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(*sts.Spec.UpdateStrategy.RollingUpdate.Partition).To(Equal(int32(3)))
		c := condition(ns, "events", CondRolloutComplete)
		Expect(c.Status).To(Equal(metav1.ConditionFalse))
		Expect(c.Reason).To(Equal("DowngradeNotAllowed"))
		Expect(c.Message).To(ContainSubstring("spec.rollout.allowDowngrade"))

		cr = getCR(ns, "events")
		cr.Spec.Rollout.AllowDowngrade = true
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		drain(rec)
		for i := 0; i < 3; i++ {
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		}
		Expect(condition(ns, "events", CondRolloutComplete).Reason).To(Equal("RolloutBlocked"))
		Expect(eventsWith(drain(rec), "RolloutBlocked")).To(Equal(1), "one Event for the transition, none for a repeat")
	})

	It("T-LIFECYCLE-011: replicas cannot change between 1 and more with JetStream, and can without it", func() {
		for _, from := range []int32{1, 3} {
			to := 4 - from
			js := newJetStreamCR(uniqueName("js-scale"), from)
			Expect(k8sClient.Create(ctx, js)).To(Succeed())
			expectInvalid(updateSpec(js.Name, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = to }),
				"spec.replicas cannot change between 1 and a larger value while JetStream is enabled")
			core := newCR(uniqueName("core-scale"))
			core.Spec.Replicas = from
			Expect(k8sClient.Create(ctx, core)).To(Succeed())
			Expect(updateSpec(core.Name, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = to })).To(Succeed())
		}
	})

	It("T-LIFECYCLE-017: ScaleDownBlocked and every status change of Ready give an Event", func() {
		ns := newNamespace()
		makeCR(ns, "events", 5, true)
		r, rec := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		cr := getCR(ns, "events")
		cr.Spec.Replicas = 3
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		drain(rec)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondRolloutComplete).Reason).To(Equal("ScaleDownBlocked"))
		Expect(eventsWith(drain(rec), "ScaleDownBlocked")).To(Equal(1))

		setReady := func(status metav1.ConditionStatus) {
			c := getCR(ns, "events")
			base := c.DeepCopy()
			for i := range c.Status.Conditions {
				if c.Status.Conditions[i].Type == CondReady {
					c.Status.Conditions[i].Status = status
				}
			}
			Expect(k8sClient.Status().Patch(ctx, c, client.MergeFrom(base))).To(Succeed())
		}
		setReady(metav1.ConditionTrue)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(eventsWith(drain(rec), "NotReady")).To(Equal(1))
	})

	It("T-LIFECYCLE-017: the metrics endpoint has reconcile errors and duration per CR and drops them with the CR", func() {
		ns := newNamespace()
		cr := makeCR(ns, "events", 1, false)
		wc, err := client.NewWithWatch(cfg, client.Options{Scheme: k8sClient.Scheme()})
		Expect(err).NotTo(HaveOccurred())
		failing := interceptor.NewClient(wc, interceptor.Funcs{

			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				return errors.New("injected")
			},
		})
		r, _ := newReconciler(failing)
		Expect(reconcileOnce(r, ns, "events")).NotTo(Succeed())
		Expect(reconcileOnce(r, ns, "events")).NotTo(Succeed())
		labels := `{name="events",namespace="` + ns + `"}`
		Expect(scrape()).To(ContainSubstring("nats_operator_reconcile_errors_total" + labels + " 2"))
		Expect(scrape()).To(ContainSubstring("nats_operator_reconcile_duration_seconds_count" + labels + " 2"))

		Expect(k8sClient.Delete(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(scrape()).NotTo(ContainSubstring(`namespace="` + ns + `"`))
	})

	It("T-LIFECYCLE-016: a configuration input that returns to the applied one does not stay pending", func() {
		ns := newNamespace()
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "events-auth", Namespace: ns},
			Data: map[string][]byte{"auth.conf": []byte("authorization { user: app, password: a }")}}
		Expect(k8sClient.Create(ctx, secret)).To(Succeed())
		cr := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		cr.Spec.Replicas = 3
		cr.Spec.Auth = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-auth"}}
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Status).To(Equal(metav1.ConditionTrue))

		good := secret.Data["auth.conf"]
		secret.Data["auth.conf"] = []byte("authorization {")
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("ConfigurationPending"))

		By("the servers kept the previous configuration, so its digest is the applied one again")
		secret.Data["auth.conf"] = good
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		c := condition(ns, "events", CondReconciled)
		Expect(c.Status).To(Equal(metav1.ConditionTrue), c.Message)
	})

	It("T-LIFECYCLE-016: the applied signal of a configuration change", func() {
		srv := func(digest string, loaded ...string) []ServerHealth {
			var out []ServerHealth
			for i, l := range loaded {
				pod := fmt.Sprintf("events-%d", i)
				out = append(out, ServerHealth{Pod: pod, Varz: &health.Varz{ConfigDigest: digest + "-" + pod, ConfigLoadTime: l}})
			}
			return out
		}
		pending := func(a map[string]string) bool { return a[annConfigPend] == "true" }
		applied := configAnnotations(nil, "A", true, srv("dA", "1", "1", "1"), 3)
		Expect(pending(applied)).To(BeFalse())
		Expect(applied).To(HaveKeyWithValue(annAppliedConfig, `{"events-0":"dA-events-0","events-1":"dA-events-1","events-2":"dA-events-2"}`))
		Expect(configAnnotations(applied, "A", true, srv("dA", "1", "1", "1"), 3)).To(Equal(applied), "a repeat writes nothing")

		By("a real change waits for the new digest on every server")
		b := configAnnotations(applied, "B", true, srv("dA", "1", "1", "1"), 3)
		Expect(pending(b)).To(BeTrue())
		mixed := append(srv("dB", "2", "2"), ServerHealth{Pod: "events-2", Varz: &health.Varz{ConfigDigest: "dA-events-2", ConfigLoadTime: "1"}})
		b = configAnnotations(b, "B", true, mixed, 3)
		Expect(pending(b)).To(BeTrue(), "one server still has the old configuration")
		done := configAnnotations(b, "B", true, srv("dB", "2", "2", "2"), 3)
		Expect(pending(done)).To(BeFalse())
		Expect(done).To(HaveKeyWithValue(annAppliedInput, "B"))
		Expect(done[annConfigBefore]).To(ContainSubstring(`"events-0":{"digest":"dB-events-0","loaded":"2"}`), "the record follows the servers")

		By("auth.conf that every server loaded while no operator was running is applied at once")
		Expect(pending(configAnnotations(applied, "A+auth", false, srv("dC", "5", "5", "5"), 3))).To(BeFalse())
		Expect(pending(configAnnotations(applied, "A+auth", false, srv("dA", "5", "5", "1"), 3))).To(BeTrue())

		By("a return to the applied content waits while a server runs the other one")
		back := configAnnotations(b, "A", true, mixed, 3)
		Expect(pending(back)).To(BeTrue())
		Expect(pending(configAnnotations(back, "A", true, srv("dA", "3", "3", "1"), 3))).To(BeFalse())

		By("a change that keeps the digest waits until every server loaded it")
		c := configAnnotations(applied, "A+comment", true, srv("dA", "1", "1", "1"), 3)
		Expect(pending(configAnnotations(c, "A+comment", true, srv("dA", "2", "2", "1"), 3))).To(BeTrue())
		Expect(pending(configAnnotations(c, "A+comment", true, srv("dA", "2", "2", "2"), 3))).To(BeFalse())

		By("a server that was down during the change does not end it for the others")
		down := srv("dA", "1", "1", "1")
		down[2].Varz = nil
		d := configAnnotations(applied, "B", true, down, 3)
		Expect(pending(configAnnotations(d, "B", true, srv("dA", "1", "1", "2"), 3))).To(BeTrue())

		By("a refused content stays pending")
		g := configAnnotations(applied, "garbage", true, srv("dA", "1", "1", "1"), 3)
		Expect(pending(configAnnotations(g, "garbage", true, srv("dA", "1", "1", "1"), 3))).To(BeTrue())
	})

	It("T-LIFECYCLE-016: a change of the auth Secret's metadata or its re-creation is no configuration change", func() {
		ns := newNamespace()
		mk := func() *corev1.Secret {
			return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "events-auth", Namespace: ns},
				Data: map[string][]byte{"auth.conf": []byte("authorization { user: app, password: a }")}}
		}
		secret := mk()
		Expect(k8sClient.Create(ctx, secret)).To(Succeed())
		cr := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		cr.Spec.Replicas = 3
		cr.Spec.Auth = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-auth"}}
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		secret.Labels = map[string]string{"team": "a"}
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Status).To(Equal(metav1.ConditionTrue))
		Expect(getCR(ns, "events").Status.Secrets[0].AppliedResourceVersion).To(Equal(secret.ResourceVersion))

		Expect(k8sClient.Delete(ctx, secret)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("SecretNotFound"))
		Expect(k8sClient.Create(ctx, mk())).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		c := condition(ns, "events", CondReconciled)
		Expect(c.Status).To(Equal(metav1.ConditionTrue), c.Message)
	})

	It("T-STORAGE-008: a PVC that stays Pending is named in PodsReady", func() {
		ns := newNamespace()
		cr := makeCR(ns, "events", 1, true)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "js-events-0", Namespace: ns, Labels: map[string]string{render.LabelClusterUID: string(cr.UID)}},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: ptr.To("no-such-class"),
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}},
			},
		})).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		c := condition(ns, "events", CondPodsReady)
		Expect(c.Status).To(Equal(metav1.ConditionFalse))
		Expect(c.Reason).To(Equal("StoragePending"))
		Expect(c.Message).To(ContainSubstring("js-events-0"))
	})

	It("T-NETWORKING-009: the schema has no field to disable the monitor or to give it TLS", func() {
		for _, path := range [][]string{{"spec", "monitor"}, {"spec", "monitoring"}, {"spec", "listeners", "monitor"}, {"spec", "tls", "monitor"}} {
			u := &unstructured.Unstructured{}
			u.SetGroupVersionKind(natsv1alpha1.GroupVersion.WithKind("NatsServerCluster"))
			u.SetName(uniqueName("monitor"))
			u.SetNamespace(testNamespace)
			Expect(unstructured.SetNestedMap(u.Object, map[string]any{"enabled": false}, path...)).To(Succeed())
			err := k8sClient.Create(ctx, u, client.FieldValidation("Strict"))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("unknown field \"" + strings.Join(path, ".") + "\""))
		}
	})
})
