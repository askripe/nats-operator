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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

func certPEM(serial int64) []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	t := &x509.Certificate{SerialNumber: big.NewInt(serial), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	Expect(err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func holder(name string) *natsv1alpha1.SecretRefHolder {
	return &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: name}}
}

func fullSecret(ns, name string, crt []byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Data: map[string][]byte{
		"tls.crt": crt, "tls.key": []byte("k"), "ca.crt": []byte("a"), "auth.conf": []byte("authorization { token: a }")}}
}

// serialHealth answers TLS handshakes with a serial number per port.
type serialHealth struct {
	fakeHealth
	serials map[int]int64
}

func (s *serialHealth) TLSSerial(_ context.Context, _ string, port int, _ bool) (*big.Int, error) {
	return big.NewInt(s.serials[port]), nil
}

// failingReads returns a client whose Get fails for the objects the predicate names.
func failingReads(fail func(client.ObjectKey, client.Object) bool) client.Client {
	wc, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	return interceptor.NewClient(wc, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey, o client.Object, opts ...client.GetOption) error {
			if fail(k, o) {
				return errors.New("injected read timeout")
			}
			return c.Get(ctx, k, o, opts...)
		},
	})
}

var _ = Describe("Referenced Secrets", func() {
	It("T-SECURITY-006: one Secret named by several references gives one entry in the status", func() {
		for name, refs := range map[string]func(*natsv1alpha1.NatsServerClusterSpec){
			"routes and CA": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("one"), CA: holder("one")}
			},
			"client and CA": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{Client: holder("one"), CA: holder("one")}
			},
			"client and routes": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{Client: holder("one"), Routes: holder("one")}
			},
			"CA and auth": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{CA: holder("one")}
				s.Auth = holder("one")
			},
			"client and auth": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{Client: holder("one")}
				s.Auth = holder("one")
			},
			"routes and auth": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("one")}
				s.Auth = holder("one")
			},
			"all four": func(s *natsv1alpha1.NatsServerClusterSpec) {
				s.TLS = &natsv1alpha1.TLSSpec{Client: holder("one"), Routes: holder("one"), CA: holder("one")}
				s.Auth = holder("one")
			},
		} {
			By(name)
			ns := newNamespace()
			sec := fullSecret(ns, "one", certPEM(7))
			Expect(k8sClient.Create(ctx, sec)).To(Succeed())
			c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
			c.Spec.Replicas = 3
			refs(&c.Spec)
			Expect(k8sClient.Create(ctx, c)).To(Succeed())
			r, _ := newReconciler(k8sClient)
			r.Health = &serialHealth{serials: map[int]int64{render.PortClient: 7, render.PortCluster: 7}}
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
			st := getCR(ns, "events").Status
			Expect(st.Secrets).To(ConsistOf(natsv1alpha1.SecretStatus{Name: "one",
				ObservedResourceVersion: sec.ResourceVersion, AppliedResourceVersion: sec.ResourceVersion}))
			Expect(st.Conditions).To(HaveLen(6))
		}
	})

	It("T-SECURITY-007: a Secret of two listeners is applied only when both present its certificate", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, fullSecret(ns, "one", certPEM(7)))).To(Succeed())
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.Replicas = 3
		c.Spec.TLS = &natsv1alpha1.TLSSpec{Client: holder("one"), Routes: holder("one")}
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		h := &serialHealth{serials: map[int]int64{render.PortClient: 7, render.PortCluster: 6}}
		r.Health = h
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("SecretRotationPending"))
		Expect(getCR(ns, "events").Status.Secrets[0].AppliedResourceVersion).To(BeEmpty())
		h.serials[render.PortCluster] = 7
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("Applied"))
	})

	It("T-SECURITY-007: a certificate that cannot be parsed is named", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, fullSecret(ns, "bad", []byte("not a certificate")))).To(Succeed())
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.TLS = &natsv1alpha1.TLSSpec{Client: holder("bad")}
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		got := condition(ns, "events", CondReconciled)
		Expect(got.Reason).To(Equal("SecretRotationPending"))
		Expect(got.Message).To(Equal("tls.crt of Secret bad cannot be parsed"))
	})

	It("T-SECURITY-005: a change that waits for a missing Secret is a blocked rollout", func() {
		ns := newNamespace()
		sec := fullSecret(ns, "events-auth", nil)
		Expect(k8sClient.Create(ctx, sec)).To(Succeed())
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.Replicas = 3
		c.Spec.Auth = holder("events-auth")
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		before := stsOf(ns, "events").ResourceVersion

		Expect(k8sClient.Delete(ctx, sec)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("SecretNotFound"))
		Expect(condition(ns, "events", CondRolloutComplete).Reason).NotTo(Equal("RolloutBlocked"), "nothing is waiting")

		cr := getCR(ns, "events")
		cr.Spec.Version = "2.15.2"
		cr.Spec.Rollout.Force = true
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		got := condition(ns, "events", CondRolloutComplete)
		Expect(got.Reason).To(Equal("RolloutBlocked"))
		Expect(got.Message).To(Equal("rollout held: referenced Secret or key not found: events-auth"))
		Expect(stsOf(ns, "events").ResourceVersion).To(Equal(before))

		By("T-READINESS-012: a version path that is not allowed is reported before the missing Secret")
		cr = getCR(ns, "events")
		cr.Spec.Version = "2.14.6"
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondRolloutComplete).Reason).To(Equal("DowngradeNotAllowed"))
		Expect(stsOf(ns, "events").ResourceVersion).To(Equal(before))
	})

	It("T-SECURITY-004: a missing system account Secret does not stop the cluster", func() {
		ns := newNamespace()
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.SystemAccount = holder("absent")
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("Applied"))
	})
})

var _ = Describe("Failed reads and writes", func() {
	It("T-RECONCILIATION-005: a failed read of the StatefulSet does not let a scale-down pass", func() {
		ns := newNamespace()
		makeCR(ns, "events", 5, true)
		fail := false
		r, _ := newReconciler(failingReads(func(_ client.ObjectKey, o client.Object) bool {
			_, sts := o.(*appsv1.StatefulSet)
			return fail && sts
		}))
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		kept := condition(ns, "events", CondPodsReady)
		cr := getCR(ns, "events")
		cr.Spec.Replicas = 3
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())

		fail = true
		Expect(reconcileOnce(r, ns, "events")).To(MatchError(ContainSubstring("injected read timeout")))
		Expect(*stsOf(ns, "events").Spec.Replicas).To(Equal(int32(5)))
		got := condition(ns, "events", CondReconciled)
		Expect(got.Reason).To(Equal("ReadFailed"))
		Expect(got.Message).To(ContainSubstring("StatefulSet events"))
		Expect(got.ObservedGeneration).To(Equal(getCR(ns, "events").Generation))
		Expect(condition(ns, "events", CondReady).Reason).To(Equal("ReadFailed"))
		Expect(condition(ns, "events", CondPodsReady)).To(Equal(kept), "the other conditions keep their values and generation")

		fail = false
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(*stsOf(ns, "events").Spec.Replicas).To(Equal(int32(5)))
		Expect(condition(ns, "events", CondRolloutComplete).Reason).To(Equal("ScaleDownBlocked"))
	})

	It("T-RECONCILIATION-005: a failed read of a PVC, a Secret or the ConfigMap writes no StatefulSet", func() {
		for _, kind := range []string{"PersistentVolumeClaim js-events-1", "Secret events-auth", "ConfigMap events-config"} {
			By(kind)
			ns := newNamespace()
			Expect(k8sClient.Create(ctx, fullSecret(ns, "events-auth", nil))).To(Succeed())
			c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
			c.Spec.Replicas = 3
			c.Spec.JetStream.Enabled = true
			c.Spec.Auth = holder("events-auth")
			Expect(k8sClient.Create(ctx, c)).To(Succeed())
			r, _ := newReconciler(failingReads(func(k client.ObjectKey, o client.Object) bool {
				gvk, err := k8sClient.GroupVersionKindFor(o)
				Expect(err).NotTo(HaveOccurred())
				return gvk.Kind+" "+k.Name == kind
			}))
			Expect(reconcileOnce(r, ns, "events")).NotTo(Succeed())
			Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeFalse())
			got := condition(ns, "events", CondReconciled)
			Expect(got.Reason).To(Equal("ReadFailed"))
			Expect(got.Message).To(ContainSubstring(kind))
		}
	})

	It("T-RECONCILIATION-005 and T-SECURITY-012: a failed write is reported before a missing Secret, with both in the message", func() {
		ns := newNamespace()
		wc, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		noCertManager := interceptor.NewClient(wc, interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				b, _ := json.Marshal(obj)
				if strings.Contains(string(b), `"kind":"Certificate"`) {
					return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}, SearchedVersions: []string{"v1"}}
				}
				return c.Apply(ctx, obj, opts...)
			},
		})
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.TLS = &natsv1alpha1.TLSSpec{CertManager: &natsv1alpha1.CertManagerSpec{
			Enabled: true, IssuerRef: natsv1alpha1.IssuerReference{Name: "ca"}}}
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(noCertManager)
		Expect(reconcileOnce(r, ns, "events")).NotTo(Succeed(), "the reconcile is retried and counted as an error")
		got := condition(ns, "events", CondReconciled)
		Expect(got.Reason).To(Equal("ApplyFailed"))
		Expect(got.Message).To(Equal(`ApplyFailed: applying Certificate events-tls failed: no matches for kind "Certificate" in version "cert-manager.io/v1"; ` +
			`SecretNotFound: referenced Secret or key not found: events-tls`))
		Expect(condition(ns, "events", CondReady).Reason).To(Equal("ApplyFailed"))
	})

	It("RECONCILIATION-005: the delay between retries grows to at most 30 seconds", func() {
		l := retryLimiter()
		var last time.Duration
		for range 40 {
			d := l.When(reconcile.Request{})
			Expect(d).To(BeNumerically(">=", last))
			Expect(d).To(BeNumerically("<=", 30*time.Second))
			last = d
		}
		Expect(last).To(Equal(30 * time.Second))
	})

	It("T-LIFECYCLE-012: a CR that is being deleted gets no object back", func() {
		ns := newNamespace()
		cr := makeCR(ns, "events", 3, true)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(k8sClient.Delete(ctx, cr, client.PropagationPolicy(metav1.DeletePropagationForeground))).To(Succeed())
		deleting := getCR(ns, "events")
		Expect(deleting.DeletionTimestamp).NotTo(BeNil())
		Expect(k8sClient.Delete(ctx, stsOf(ns, "events"), client.PropagationPolicy(metav1.DeletePropagationBackground))).To(Succeed())
		Expect(k8sClient.Delete(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}})).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(exists(&appsv1.StatefulSet{}, ns, "events")).To(BeFalse())
		Expect(exists(&corev1.Service{}, ns, "events")).To(BeFalse())
		Expect(getCR(ns, "events").ResourceVersion).To(Equal(deleting.ResourceVersion), "no status write")
	})
})

// stuckHealth does not answer for servers of CRs named dead-* until the context of the test ends,
// and counts the reads of the others.
type stuckHealth struct {
	fakeHealth
	release chan struct{}
	cmu     sync.Mutex
	stuck   map[string]bool
	reads   int
}

func (s *stuckHealth) Healthz(ctx context.Context, host, query string) health.Result {
	if strings.HasPrefix(host, "dead-") {
		s.cmu.Lock()
		s.stuck[host] = true
		s.cmu.Unlock()
		<-s.release
		return health.Result{Error: "timeout"}
	}
	s.cmu.Lock()
	s.reads++
	s.cmu.Unlock()
	return s.fakeHealth.Healthz(ctx, host, query)
}

func (s *stuckHealth) seen() (int, int) {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	return len(s.stuck), s.reads
}

var _ = Describe("Concurrent reads", func() {
	It("T-READINESS-013: three clusters that do not answer delay neither each other's servers nor a fourth cluster", func() {
		ns := newNamespace()
		mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme.Scheme, Metrics: metricsserver.Options{BindAddress: "0"},
			Cache:      cache.Options{DefaultNamespaces: map[string]cache.Config{ns: {}}},
			Controller: config.Controller{SkipNameValidation: ptr.To(true)}})
		Expect(err).NotTo(HaveOccurred())
		h := &stuckHealth{release: make(chan struct{}), stuck: map[string]bool{}}
		r := &NatsServerClusterReconciler{Client: mgr.GetClient(), Scheme: scheme.Scheme, Recorder: events.NewFakeRecorder(1000), Health: h,
			HostOf: func(pod string) string { return pod }, Options: render.DefaultOptions(), ResyncPeriod: 200 * time.Millisecond}
		Expect(r.SetupWithManager(mgr)).To(Succeed())
		mctx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			Expect(mgr.Start(mctx)).To(Succeed())
		}()
		defer func() { close(h.release); stop(); <-done }()

		for _, n := range []string{"dead-a", "dead-b", "dead-c"} {
			makeCR(ns, n, 3, false)
		}
		Eventually(func() int { n, _ := h.seen(); return n }, 20*time.Second, 50*time.Millisecond).
			Should(Equal(9), "all three servers of all three clusters are read at the same time")
		makeCR(ns, "live", 1, false)
		Eventually(func() int { _, n := h.seen(); return n }, 20*time.Second, 50*time.Millisecond).
			Should(BeNumerically(">=", 5), "the fourth cluster is read again and again")
	})
})

var _ = Describe("State in annotations", func() {
	It("T-RECONCILIATION-011: the contract lists every annotation the operator writes", func() {
		spec, err := os.ReadFile(filepath.Join("..", "..", "openspec", "specs", "reconciliation", "spec.md"))
		Expect(err).NotTo(HaveOccurred())
		_, section, ok := strings.Cut(string(spec), "### Requirement RECONCILIATION-011")
		Expect(ok).To(BeTrue())
		inSpec := map[string]bool{}
		for _, line := range strings.Split(section, "\n") {
			if cells := strings.Split(line, "|"); len(cells) == 5 {
				for _, m := range regexp.MustCompile("`([a-z-]+)`").FindAllStringSubmatch(cells[2], -1) {
					inSpec[m[1]] = true
				}
			}
		}
		inCode := map[string]bool{}
		for _, a := range []string{AnnotationTemplateHash, AnnotationStepStarted, AnnotationPending, AnnotationForcedGen, AnnotationScaledFrom,
			AnnotationRemovalAsked, render.AnnotationRestartHash, annConfigStage, annConfigInput, annConfigBefore, annConfigPend,
			annAppliedInput, annAppliedConfig, annCAInput, annCABefore, annCAPend} {
			inCode[strings.TrimPrefix(a, "nats.askripe.github.io/")] = true
		}
		Expect(inCode).To(Equal(inSpec))
	})
})

var _ = Describe("Condition reasons", func() {
	It("T-READINESS-012: the reasons in the code are those of the contract", func() {
		spec, err := os.ReadFile(filepath.Join("..", "..", "openspec", "specs", "readiness", "spec.md"))
		Expect(err).NotTo(HaveOccurred())
		_, section, ok := strings.Cut(string(spec), "### Requirement READINESS-012")
		Expect(ok).To(BeTrue())
		section, _, _ = strings.Cut(section, "Basis:")
		inSpec := map[string]bool{}
		for _, line := range strings.Split(section, "\n") {
			cells := strings.Split(line, "|")
			if len(cells) < 6 || !strings.Contains(cells[2], "`") {
				continue
			}
			for _, m := range regexp.MustCompile("`([A-Z][A-Za-z]+)`").FindAllStringSubmatch(cells[3], -1) {
				inSpec[m[1]] = true
			}
		}
		Expect(len(inSpec)).To(BeNumerically(">", 20))

		files, err := filepath.Glob("*.go")
		Expect(err).NotTo(HaveOccurred())
		var code strings.Builder
		for _, f := range files {
			if !strings.HasSuffix(f, "_test.go") {
				b, err := os.ReadFile(f)
				Expect(err).NotTo(HaveOccurred())
				code.Write(b)
			}
		}
		inCode := map[string]bool{}
		for _, p := range []string{
			`cond\(Cond\w+, (?:true|false), "([A-Z]\w+)"`, `(?:fail|add)\("([A-Z]\w+)"`, `Reason: +"([A-Z]\w+)"`,
			`rollout\.Message = "([A-Z]\w+)"`, `return "([A-Z]\w+)", `, `reason :?= "([A-Z]\w+)"`,
		} {
			for _, m := range regexp.MustCompile(p).FindAllStringSubmatch(code.String(), -1) {
				inCode[m[1]] = true
			}
		}
		Expect(inCode).To(Equal(inSpec))
	})

	It("T-READINESS-012: a blocked scale-down is reported before a held rollout", func() {
		ns := newNamespace()
		makeCR(ns, "events", 5, true)
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		cr := getCR(ns, "events")
		cr.Spec.Replicas = 3
		cr.Spec.Version = "2.15.2"
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(stsOf(ns, "events").Annotations).To(HaveKeyWithValue(AnnotationPending, "true"))
		Expect(condition(ns, "events", CondRolloutComplete).Reason).To(Equal("ScaleDownBlocked"))
	})

	It("T-READINESS-012: the first reason in the order of the contract wins", func() {
		var p problems
		for i := len(reconciledReasons) - 1; i >= 0; i-- {
			p.add(reconciledReasons[i], "m")
		}
		c := p.condition("", 1)
		Expect(c.Reason).To(Equal("ReadFailed"))
		Expect(c.Message).To(HavePrefix("ReadFailed: m; ApplyFailed: m; SecretNotFound: m; NameConflict: m; StaleStorage: m; "))
	})
})
