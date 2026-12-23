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
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

type fakeHealth struct {
	mu   sync.Mutex
	full map[string]health.Result
	// digest is the first part of every config_digest; empty means "d1". The digests differ
	// between servers, as with NATS, because server_name is part of the parsed configuration.
	digest string
}

func (f *fakeHealth) Healthz(_ context.Context, host, query string) health.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	pod := strings.Split(host, ".")[0]
	if r, ok := f.full[pod]; ok && query == "" {
		return r
	}
	return health.Result{Reachable: true, OK: true}
}

func (f *fakeHealth) Varz(_ context.Context, host string) (health.Varz, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.digest
	if d == "" {
		d = "d1"
	}
	return health.Varz{Version: natsv1alpha1.DefaultVersion, ConfigDigest: d + "-" + strings.Split(host, ".")[0]}, nil
}

func (f *fakeHealth) Meta(_ context.Context, _ string) (health.MetaGroup, error) {
	return health.MetaGroup{}, errors.New("no meta group in this test")
}

func (f *fakeHealth) Streams(_ context.Context, _ string) ([]health.Stream, error) {
	return nil, nil
}

func (f *fakeHealth) TLSSerial(_ context.Context, _ string, _ int, _ bool) (*big.Int, error) {
	return nil, errors.New("no TLS in envtest")
}

var fixedNow = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

func newReconciler(c client.Client) (*NatsServerClusterReconciler, *events.FakeRecorder) {
	rec := events.NewFakeRecorder(100)
	return &NatsServerClusterReconciler{
		Client: c, Scheme: scheme.Scheme, Recorder: rec, Health: &fakeHealth{},
		Options: render.DefaultOptions(), Now: func() time.Time { return fixedNow },
		HostOf: func(pod string) string { return pod },
	}, rec
}

func newNamespace() string {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "t-"}}
	Expect(k8sClient.Create(ctx, ns)).To(Succeed())
	return ns.Name
}

func makeCR(ns, name string, replicas int32, js bool) *natsv1alpha1.NatsServerCluster {
	c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	c.Spec.Replicas = replicas
	c.Spec.JetStream.Enabled = js
	Expect(k8sClient.Create(ctx, c)).To(Succeed())
	return c
}

func reconcileOnce(r *NatsServerClusterReconciler, ns, name string) error {
	_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: ns, Name: name}})
	return err
}

func getCR(ns, name string) *natsv1alpha1.NatsServerCluster {
	c := &natsv1alpha1.NatsServerCluster{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, c)).To(Succeed())
	return c
}

func condition(ns, name, t string) *metav1.Condition {
	return meta.FindStatusCondition(getCR(ns, name).Status.Conditions, t)
}

func exists(obj client.Object, ns, name string) bool {
	err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return false
	}
	Expect(err).NotTo(HaveOccurred())
	return true
}

func drain(rec *events.FakeRecorder) []string {
	var out []string
	for {
		select {
		case e := <-rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

func managedObjects(ns, name string) []client.Object {
	return []client.Object{&appsv1.StatefulSet{}, &corev1.Service{}, &corev1.Service{}, &corev1.ConfigMap{}, &policyv1.PodDisruptionBudget{}}
}

var _ = Describe("Reconciliation", func() {
	It("T-RECONCILIATION-002 and T-API-002: objects carry the controller reference and labels and stay in the CR namespace", func() {
		ns := newNamespace()
		cr := makeCR(ns, "events", 3, true)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		names := map[client.Object]string{
			&appsv1.StatefulSet{}: "events", &corev1.Service{}: "events", &corev1.ConfigMap{}: "events-config",
			&policyv1.PodDisruptionBudget{}: "events",
		}
		headless := &corev1.Service{}
		Expect(exists(headless, ns, "events-headless")).To(BeTrue())
		names[headless] = "events-headless"
		for obj, n := range names {
			Expect(exists(obj, ns, n)).To(BeTrue(), n)
			Expect(metav1.IsControlledBy(obj, cr)).To(BeTrue(), n)
			Expect(obj.GetNamespace()).To(Equal(ns))
			Expect(obj.GetLabels()).To(HaveKeyWithValue("app.kubernetes.io/managed-by", "nats-operator"))
			Expect(obj.GetLabels()).To(HaveKeyWithValue("app.kubernetes.io/instance", "events"))
			Expect(obj.GetLabels()).To(HaveKeyWithValue("app.kubernetes.io/name", "nats"))
		}
		sts := &appsv1.StatefulSet{}
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(sts.Spec.VolumeClaimTemplates[0].Labels).To(HaveKeyWithValue(render.LabelClusterUID, string(cr.UID)))

		By("no object of this CR in another namespace")
		for _, list := range []client.ObjectList{&appsv1.StatefulSetList{}, &corev1.ServiceList{}, &corev1.ConfigMapList{}, &policyv1.PodDisruptionBudgetList{}} {
			Expect(k8sClient.List(ctx, list, client.MatchingLabels{"app.kubernetes.io/managed-by": "nats-operator"})).To(Succeed())
			items, _ := meta.ExtractList(list)
			for _, it := range items {
				o := it.(client.Object)
				if metav1.IsControlledBy(o, cr) {
					Expect(o.GetNamespace()).To(Equal(ns))
				}
			}
		}
	})

	It("T-RECONCILIATION-003: repeated reconcile writes nothing, for 1 and 3 servers", func() {
		for _, n := range []int32{1, 3} {
			ns := newNamespace()
			makeCR(ns, "events", n, true)
			r, _ := newReconciler(k8sClient)
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
			rv := func() map[string]string {
				m := map[string]string{"cr": getCR(ns, "events").ResourceVersion}
				for _, x := range []struct {
					o client.Object
					n string
				}{{&appsv1.StatefulSet{}, "events"}, {&corev1.Service{}, "events"}, {&corev1.Service{}, "events-headless"}, {&corev1.ConfigMap{}, "events-config"}} {
					if exists(x.o, ns, x.n) {
						m[x.n+"/"+x.o.GetObjectKind().GroupVersionKind().Kind] = x.o.GetResourceVersion()
					}
				}
				if pdb := (&policyv1.PodDisruptionBudget{}); exists(pdb, ns, "events") {
					m["pdb"] = pdb.ResourceVersion
				}
				return m
			}
			before := rv()
			for i := 0; i < 5; i++ {
				Expect(reconcileOnce(r, ns, "events")).To(Succeed())
			}
			Expect(rv()).To(Equal(before), "replicas %d", n)
		}
	})

	It("T-RECONCILIATION-004: a deleted or changed object is restored and foreign fields are kept", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, false)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		svc := &corev1.Service{}
		Expect(exists(svc, ns, "events")).To(BeTrue())
		Expect(k8sClient.Delete(ctx, svc)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&corev1.Service{}, ns, "events")).To(BeTrue())

		Expect(exists(svc, ns, "events")).To(BeTrue())
		svc.Spec.Ports[0].Port = 4333
		if svc.Annotations == nil {
			svc.Annotations = map[string]string{}
		}
		svc.Annotations["example.com/foreign"] = "kept"
		Expect(k8sClient.Update(ctx, svc)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		after := &corev1.Service{}
		Expect(exists(after, ns, "events")).To(BeTrue())
		Expect(after.Spec.Ports[0].Port).To(Equal(int32(4222)))
		Expect(after.Annotations).To(HaveKeyWithValue("example.com/foreign", "kept"))
	})

	It("T-RECONCILIATION-005: a failed StatefulSet write leaves the written objects and converges later", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, true)
		wc, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		failing := true
		ic := interceptor.NewClient(wc, interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				b, _ := json.Marshal(obj)
				if failing && strings.Contains(string(b), `"kind":"StatefulSet"`) {
					return errors.New("injected API error")
				}
				return c.Apply(ctx, obj, opts...)
			},
		})
		r, _ := newReconciler(ic)
		Expect(reconcileOnce(r, ns, "events")).NotTo(Succeed())
		Expect(exists(&corev1.ConfigMap{}, ns, "events-config")).To(BeTrue())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeFalse())
		c := condition(ns, "events", CondReconciled)
		Expect(c.Status).To(Equal(metav1.ConditionFalse))
		Expect(c.Reason).To(Equal("ApplyFailed"))
		Expect(c.Message).To(ContainSubstring("StatefulSet events"))

		failing = false
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeTrue())
		Expect(condition(ns, "events", CondReconciled).Status).To(Equal(metav1.ConditionTrue))
	})

	It("T-RECONCILIATION-006: a same-named foreign object is not touched", func() {
		ns := newNamespace()
		foreign := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns, Labels: map[string]string{"owner": "someone"}},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "web", Port: 80, TargetPort: intstr.FromInt32(8080)}}},
		}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		before := &corev1.Service{}
		Expect(exists(before, ns, "events")).To(BeTrue())
		makeCR(ns, "events", 3, false)
		r, rec := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		after := &corev1.Service{}
		Expect(exists(after, ns, "events")).To(BeTrue())
		Expect(after.ResourceVersion).To(Equal(before.ResourceVersion))
		c := condition(ns, "events", CondReconciled)
		Expect(c.Reason).To(Equal("NameConflict"))
		Expect(c.Message).To(ContainSubstring("Service/events"))
		Expect(strings.Join(drain(rec), "\n")).To(ContainSubstring("NameConflict"))
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeTrue(), "client Service conflict does not block the StatefulSet")

		By("a headless Service conflict blocks the StatefulSet")
		ns2 := newNamespace()
		Expect(k8sClient.Create(ctx, &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "events-headless", Namespace: ns2},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "web", Port: 80}}},
		})).To(Succeed())
		makeCR(ns2, "events", 3, false)
		Expect(reconcileOnce(r, ns2, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns2, "events")).To(BeFalse())
	})

	It("T-RECONCILIATION-007: the PDB is deleted when scaling to one server; a foreign PDB stays", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, false)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&policyv1.PodDisruptionBudget{}, ns, "events")).To(BeTrue())
		Expect(k8sClient.Create(ctx, &policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: ns, Labels: render.Labels(getCR(ns, "events"))},
			Spec:       policyv1.PodDisruptionBudgetSpec{MaxUnavailable: ptr.To(intstr.FromInt32(1)), Selector: &metav1.LabelSelector{}},
		})).To(Succeed())

		c := getCR(ns, "events")
		c.Spec.Replicas = 1
		Expect(k8sClient.Update(ctx, c)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&policyv1.PodDisruptionBudget{}, ns, "events")).To(BeFalse())
		Expect(exists(&policyv1.PodDisruptionBudget{}, ns, "foreign")).To(BeTrue())
	})

	It("T-STORAGE-007: PVCs of another cluster stop the StatefulSet until adoption", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "js-events-0", Namespace: ns, Labels: map[string]string{render.LabelClusterUID: "old"}},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}},
			},
		})).To(Succeed())
		makeCR(ns, "events", 3, true)
		r, rec := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeFalse())
		c := condition(ns, "events", CondReconciled)
		Expect(c.Reason).To(Equal("StaleStorage"))
		Expect(c.Message).To(ContainSubstring("js-events-0"))
		Expect(strings.Join(drain(rec), "\n")).To(ContainSubstring("StaleStorage"))

		cr := getCR(ns, "events")
		cr.Spec.JetStream.FileStore.AdoptExisting = true
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeTrue())
	})

	It("T-SECURITY-004 and T-SECURITY-006: a missing Secret stops the StatefulSet; versions are recorded", func() {
		ns := newNamespace()
		cr := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		cr.Spec.Replicas = 3
		cr.Spec.Auth = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-auth"}}
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		r, rec := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeFalse())
		c := condition(ns, "events", CondReconciled)
		Expect(c.Reason).To(Equal("SecretNotFound"))
		Expect(c.Message).To(ContainSubstring("events-auth"))
		Expect(strings.Join(drain(rec), "\n")).To(ContainSubstring("SecretNotFound"))

		By("a Secret without the key is still missing")
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "events-auth", Namespace: ns}, Data: map[string][]byte{"other": []byte("x")}}
		Expect(k8sClient.Create(ctx, s)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Message).To(ContainSubstring("events-auth/auth.conf"))

		s.Data = map[string][]byte{"auth.conf": []byte("authorization { token: a }")}
		Expect(k8sClient.Update(ctx, s)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeTrue())
		st := getCR(ns, "events").Status.Secrets
		Expect(st).To(HaveLen(1))
		Expect(st[0].ObservedResourceVersion).To(Equal(s.ResourceVersion))
	})

	It("T-LIFECYCLE-002: a template change does not start rolling while the cluster is not healthy", func() {
		ns := newNamespace()
		makeCR(ns, "events", 3, true)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondPodsReady).Status).To(Equal(metav1.ConditionFalse), "envtest has no pods")

		cr := getCR(ns, "events")
		cr.Spec.Image = "nats:2.15.3"
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(*sts.Spec.UpdateStrategy.RollingUpdate.Partition).To(Equal(int32(3)))
		Expect(sts.Spec.Template.Spec.Containers[0].Image).To(Equal("nats:2.15.3"))
		c := condition(ns, "events", CondRolloutComplete)
		Expect(c.Reason).To(Equal("RolloutBlocked"))
		Expect(c.Message).To(Equal("rollout not started: PodsReady is not True; Degraded is not False"), "every failing precondition")

		By("spec.rollout.force skips the precondition")
		cr = getCR(ns, "events")
		cr.Spec.Rollout.Force = true
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(*sts.Spec.UpdateStrategy.RollingUpdate.Partition).To(Equal(int32(2)))
	})
})

var _ = Describe("Reconcile triggers", Ordered, func() {
	var stop context.CancelFunc

	BeforeAll(func() {
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme.Scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
		Expect(err).NotTo(HaveOccurred())
		r := &NatsServerClusterReconciler{
			Client: mgr.GetClient(), Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(100), Health: &fakeHealth{},
			HostOf:  func(pod string) string { return pod },
			Options: render.DefaultOptions(), ResyncPeriod: time.Hour,
		}
		Expect(r.SetupWithManager(mgr)).To(Succeed())
		var mctx context.Context
		mctx, stop = context.WithCancel(ctx)
		go func() {
			defer GinkgoRecover()
			Expect(mgr.Start(mctx)).To(Succeed())
		}()
	})

	AfterAll(func() { stop() })

	It("T-RECONCILIATION-009: a referenced Secret change reconciles within 30 seconds; an unrelated one does not", func() {
		ns := newNamespace()
		auth := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "events-auth", Namespace: ns},
			Data: map[string][]byte{"auth.conf": []byte("authorization { token: a }")}}
		Expect(k8sClient.Create(ctx, auth)).To(Succeed())
		other := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: ns}, Data: map[string][]byte{"k": []byte("v")}}
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		cr := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		cr.Spec.Replicas = 3
		cr.Spec.Auth = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-auth"}}
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())

		observed := func() string {
			s := getCR(ns, "events").Status.Secrets
			if len(s) == 0 {
				return ""
			}
			return s[0].ObservedResourceVersion
		}
		Eventually(observed, 30*time.Second, 200*time.Millisecond).Should(Equal(auth.ResourceVersion))

		rvBefore := getCR(ns, "events").ResourceVersion
		other.Data["k"] = []byte("w")
		Expect(k8sClient.Update(ctx, other)).To(Succeed())
		Consistently(func() string { return getCR(ns, "events").ResourceVersion }, 3*time.Second, 200*time.Millisecond).Should(Equal(rvBefore))

		auth.Data["auth.conf"] = []byte("authorization { token: b }")
		Expect(k8sClient.Update(ctx, auth)).To(Succeed())
		Eventually(observed, 30*time.Second, 200*time.Millisecond).Should(Equal(auth.ResourceVersion))
	})
})

type jszHealth struct {
	fakeHealth
	streams []health.Stream
	errs    map[string]error
}

func (j *jszHealth) Streams(_ context.Context, host string) ([]health.Stream, error) {
	return j.streams, j.errs[host]
}

var _ = Describe("Scale-down guard", func() {
	It("LIFECYCLE-010: the StatefulSet keeps its servers until streams fit, the target is acknowledged and the system account Secret exists", func() {
		ns := newNamespace()
		makeCR(ns, "events", 5, true)
		r, _ := newReconciler(k8sClient)
		jh := &jszHealth{streams: []health.Stream{
			{Account: "A", Name: "ORDERS", Replicas: 5, Servers: []string{"events-0", "events-1", "events-2", "events-3", "events-4"}},
			{Account: "A", Name: "LOGS", Replicas: 1, Servers: []string{"events-4"}},
		}}
		r.Health = jh
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		cr := getCR(ns, "events")
		cr.Spec.Replicas = 3
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(*sts.Spec.Replicas).To(Equal(int32(5)))
		c := condition(ns, "events", CondRolloutComplete)
		Expect(c.Reason).To(Equal("ScaleDownBlocked"))
		for _, part := range []string{"'A > ORDERS' has 5 replicas", "'A > LOGS' has replicas only on servers to be removed",
			"spec.scaleDown.acknowledge must equal 3", "spec.systemAccount.secretRef"} {
			Expect(c.Message).To(ContainSubstring(part))
		}
		cm := &corev1.ConfigMap{}
		Expect(exists(cm, ns, "events-config")).To(BeTrue())
		Expect(cm.Data["nats.conf"]).To(ContainSubstring("events-4.events-headless"), "routes still cover the running servers")

		By("all checks pass")
		jh.streams = []health.Stream{{Account: "A", Name: "ORDERS", Replicas: 3, Servers: []string{"events-0", "events-1", "events-2"}}}
		cr = getCR(ns, "events")
		cr.Spec.ScaleDown = &natsv1alpha1.ScaleDownSpec{Acknowledge: ptr.To(int32(3))}
		cr.Spec.SystemAccount = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "sys"}}
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		blocked := func(message string) {
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
			Expect(exists(sts, ns, "events")).To(BeTrue())
			Expect(*sts.Spec.Replicas).To(Equal(int32(5)))
			c := condition(ns, "events", CondRolloutComplete)
			Expect(c.Reason).To(Equal("ScaleDownBlocked"))
			Expect(c.Message).To(Equal(message))
		}
		blocked("spec.systemAccount.secretRef must name an existing Secret: sys not found")
		sys := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sys", Namespace: ns}, Data: map[string][]byte{"user": []byte("admin")}}
		Expect(k8sClient.Create(ctx, sys)).To(Succeed())
		blocked("system account Secret sys has no key password")
		sys.Data["password"] = []byte("s3cret")
		Expect(k8sClient.Update(ctx, sys)).To(Succeed())

		By("servers whose streams are not known are named with the cause")
		jh.errs = map[string]error{"events-3": health.ErrDisabled, "events-1": errors.New("the answer of /jsz exceeds 32 MiB")}
		blocked("stream placement unknown: events-1: the answer of /jsz exceeds 32 MiB, events-3: JetStream is disabled")
		jh.errs = nil

		By("a server whose stream replica is behind blocks, also one that stays")
		jh.full = map[string]health.Result{"events-0": {Reachable: true, Error: "HTTP 503: JetStream stream 'A > ORDERS' is not current"}}
		blocked("server events-0 is not healthy: HTTP 503: JetStream stream 'A > ORDERS' is not current")
		jh.full = map[string]health.Result{"events-4": {Reachable: true, Error: "HTTP 503: JetStream stream 'A > ORDERS' is not current"}}
		blocked("server events-4 is not healthy: HTTP 503: JetStream stream 'A > ORDERS' is not current")
		jh.full = map[string]health.Result{"events-1": {Error: "timeout"}}
		blocked("server events-1 is not healthy: timeout")
		jh.full = nil
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(*sts.Spec.Replicas).To(Equal(int32(3)))
	})
})

type fakeRemover struct{ calls []string }

func (f *fakeRemover) RemoveServer(_ context.Context, url, user, password, server string, _ []byte) error {
	f.calls = append(f.calls, url+" "+user+":"+password+" "+server)
	return nil
}

type peerHealth struct {
	fakeHealth
	peers []string
	err   error
}

func (p *peerHealth) Meta(_ context.Context, _ string) (health.MetaGroup, error) {
	return health.MetaGroup{Size: len(p.peers), Peers: p.peers}, p.err
}

var _ = Describe("Peer removal", func() {
	It("LIFECYCLE-010: after the scale-down the removed servers leave the meta group one at a time from the highest ordinal", func() {
		ns := newNamespace()
		makeCR(ns, "events", 5, true)
		r, _ := newReconciler(k8sClient)
		ph := &peerHealth{peers: []string{"events-0", "events-1", "events-2", "events-3", "events-4"}}
		rm := &fakeRemover{}
		r.Health, r.Remover = ph, rm
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		Expect(k8sClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sys", Namespace: ns},
			Data: map[string][]byte{"user": []byte("admin"), "password": []byte("s3cret")}})).To(Succeed())
		cr := getCR(ns, "events")
		cr.Spec.Replicas = 3
		cr.Spec.ScaleDown = &natsv1alpha1.ScaleDownSpec{Acknowledge: ptr.To(int32(3))}
		cr.Spec.SystemAccount = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "sys"}}
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())

		By("the StatefulSet is reduced and events-4 is removed first")
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(*sts.Spec.Replicas).To(Equal(int32(3)))
		Expect(rm.calls).To(Equal([]string{"nats://events-0.events-headless." + ns + ".svc:4222 admin:s3cret events-4"}))
		Expect(condition(ns, "events", CondRolloutComplete).Reason).To(Equal("PeerRemovalPending"))

		By("an answer without a meta group is no evidence that the servers are gone")
		ph.err = health.ErrDisabled
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		c := condition(ns, "events", CondRolloutComplete)
		Expect(c.Reason).To(Equal("PeerRemovalPending"))
		Expect(c.Message).To(Equal("meta group unknown: events-0: JetStream is disabled"))
		ph.err = nil

		By("no second request while events-4 is still listed")
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(rm.calls).To(HaveLen(1))

		By("events-3 follows after events-4 left")
		ph.peers = []string{"events-0", "events-1", "events-2", "events-3"}
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(rm.calls).To(HaveLen(2))
		Expect(rm.calls[1]).To(HaveSuffix(" events-3"))

		By("done when the meta group has the target size")
		ph.peers = []string{"events-0", "events-1", "events-2"}
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondRolloutComplete).Reason).NotTo(Equal("PeerRemovalPending"))
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(sts.Annotations).NotTo(HaveKey(AnnotationScaledFrom))
	})
})

var _ = Describe("cert-manager", func() {
	It("T-SECURITY-012: the operator requests a Certificate, waits for its Secret and removes the Certificate when disabled", func() {
		ns := newNamespace()
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.Replicas = 3
		c.Spec.TLS = &natsv1alpha1.TLSSpec{CertManager: &natsv1alpha1.CertManagerSpec{
			Enabled: true, IssuerRef: natsv1alpha1.IssuerReference{Name: "internal-ca", Kind: "ClusterIssuer"}}}
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())

		cert := &unstructured.Unstructured{}
		cert.SetAPIVersion("cert-manager.io/v1")
		cert.SetKind("Certificate")
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "events-tls"}, cert)).To(Succeed())
		Expect(metav1.IsControlledBy(cert, getCR(ns, "events"))).To(BeTrue())
		name, _, _ := unstructured.NestedString(cert.Object, "spec", "issuerRef", "name")
		Expect(name).To(Equal("internal-ca"))
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeFalse(), "waits for the issued Secret")
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("SecretNotFound"))

		Expect(k8sClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "events-tls", Namespace: ns},
			Data: map[string][]byte{"tls.crt": []byte("c"), "tls.key": []byte("k"), "ca.crt": []byte("a")}})).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(exists(sts, ns, "events")).To(BeTrue())
		Expect(getCR(ns, "events").Status.Endpoints.Client).To(HavePrefix("tls://"))

		cr := getCR(ns, "events")
		cr.Spec.TLS.CertManager.Enabled = false
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "events-tls"}, cert)
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "Certificate removed")
		Expect(exists(&corev1.Secret{}, ns, "events-tls")).To(BeTrue(), "the issued Secret is left to cert-manager")
	})

	It("T-SECURITY-012: certManager together with client or routes is rejected", func() {
		ns := newNamespace()
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.TLS = &natsv1alpha1.TLSSpec{
			CertManager: &natsv1alpha1.CertManagerSpec{Enabled: true, IssuerRef: natsv1alpha1.IssuerReference{Name: "ca"}},
			Client:      &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "certs"}},
		}
		err := k8sClient.Create(ctx, c)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("spec.tls.certManager.enabled excludes spec.tls.client and spec.tls.routes"))
	})
})

var _ = Describe("status write", func() {
	It("T-RECONCILIATION-003: a status write from a stale read is not refused", func() {
		ns := newNamespace()
		makeCR(ns, "events", 1, false)
		stale := getCR(ns, "events")
		fresh := stale.DeepCopy()
		fresh.Status.Version = "2.14.0"
		Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
		Expect(getCR(ns, "events").ResourceVersion).NotTo(Equal(stale.ResourceVersion))

		wc, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		ic := interceptor.NewClient(wc, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if cr, ok := obj.(*natsv1alpha1.NatsServerCluster); ok && key.Name == "events" {
					stale.DeepCopyInto(cr)
					return nil
				}
				return c.Get(ctx, key, obj, opts...)
			},
		})
		r, _ := newReconciler(ic)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed(), "no conflict on the stale resourceVersion")
		Expect(condition(ns, "events", CondReconciled)).NotTo(BeNil())
		Expect(getCR(ns, "events").Status.Endpoints.Client).To(HavePrefix("nats://"))
	})
})

var _ = Describe("PVC retention on an API server without support", func() {
	It("T-LIFECYCLE-013: a Delete that the API server cannot apply is reported and not sent", func() {
		ns := newNamespace()
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.Replicas = 3
		c.Spec.JetStream.Enabled = true
		c.Spec.JetStream.FileStore.Retention.WhenDeleted = natsv1alpha1.RetentionDelete
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		r.Options.PVCRetentionUnsupported = true
		r.Options.ServerVersion = "v1.26.6"
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "events"}, sts)).To(Succeed())
		if mu := sts.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable; mu != nil {
			Expect(mu.IntVal).To(Equal(int32(1)), "only the API server default may appear")
		}
		Expect(sts.Spec.PersistentVolumeClaimRetentionPolicy == nil || sts.Spec.PersistentVolumeClaimRetentionPolicy.WhenDeleted != appsv1.DeletePersistentVolumeClaimRetentionPolicyType).To(BeTrue(), "Delete not sent")
		c2 := condition(ns, "events", CondReconciled)
		Expect(c2.Status).To(Equal(metav1.ConditionTrue))
		Expect(c2.Message).To(ContainSubstring("PVC retention Delete not applied: Kubernetes v1.26.6 does not support persistentVolumeClaimRetentionPolicy"))
		rv := sts.ResourceVersion
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "events"}, sts)).To(Succeed())
		Expect(sts.ResourceVersion).To(Equal(rv))
	})
})
