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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

const testNamespace = "default"

var nameSeq int

func uniqueName(prefix string) string {
	nameSeq++
	return fmt.Sprintf("%s-%d", prefix, nameSeq)
}

func newCR(name string) *natsv1alpha1.NatsServerCluster {
	return &natsv1alpha1.NatsServerCluster{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace},
	}
}

func newJetStreamCR(name string, replicas int32) *natsv1alpha1.NatsServerCluster {
	cr := newCR(name)
	cr.Spec.Replicas = replicas
	cr.Spec.JetStream.Enabled = true
	cr.Spec.JetStream.FileStore.StorageClassName = ptr.To("fast")
	return cr
}

func get(name string) *natsv1alpha1.NatsServerCluster {
	cr := &natsv1alpha1.NatsServerCluster{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: testNamespace}, cr)).To(Succeed())
	return cr
}

func expectInvalid(err error, field string) {
	Expect(err).To(HaveOccurred())
	Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected Invalid, got %v", err)
	Expect(err.Error()).To(ContainSubstring(field))
}

func updateSpec(name string, mutate func(*natsv1alpha1.NatsServerCluster)) error {
	cr := get(name)
	mutate(cr)
	return k8sClient.Update(ctx, cr)
}

func crd() *apiextensionsv1.CustomResourceDefinition {
	c := &apiextensionsv1.CustomResourceDefinition{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "natsserverclusters.nats.askripe.github.io"}, c)).To(Succeed())
	return c
}

var _ = Describe("NatsServerCluster API", func() {
	BeforeEach(func() {
		Expect(apiextensionsv1.AddToScheme(k8sClient.Scheme())).To(Succeed())
	})

	It("T-API-002: the CRD is namespaced and a cluster-scoped request is rejected", func() {
		Expect(crd().Spec.Scope).To(Equal(apiextensionsv1.NamespaceScoped))

		cr := newCR(uniqueName("noscope"))
		cr.Namespace = ""
		err := k8sClient.Create(ctx, cr)
		Expect(err).To(HaveOccurred())
	})

	It("T-API-004: a minimal CR is stored with every default", func() {
		name := uniqueName("minimal")
		Expect(k8sClient.Create(ctx, newCR(name))).To(Succeed())
		s := get(name).Spec

		Expect(s.Replicas).To(Equal(int32(1)))
		Expect(s.Version).To(Equal(natsv1alpha1.DefaultVersion))
		Expect(s.JetStream.Enabled).To(BeFalse())
		Expect(s.JetStream.Storage).To(Equal(natsv1alpha1.StorageFile))
		Expect(s.JetStream.FileStore.Size.Cmp(resource.MustParse("10Gi"))).To(Equal(0))
		Expect(s.JetStream.MemoryStore.Size.Cmp(resource.MustParse("1Gi"))).To(Equal(0))
		Expect(s.JetStream.FileStore.Retention.WhenDeleted).To(Equal(natsv1alpha1.RetentionRetain))
		Expect(s.JetStream.FileStore.Retention.WhenScaled).To(Equal(natsv1alpha1.RetentionRetain))
		Expect(s.Service.Type).To(Equal("ClusterIP"))
		Expect(s.Advertise.ClientURLs).To(BeFalse())
		Expect(s.LameDuck.GracePeriod.Duration).To(Equal(10 * time.Second))
		Expect(s.LameDuck.Duration.Duration).To(Equal(30 * time.Second))
		Expect(s.Rollout.StepTimeout.Duration).To(Equal(10 * time.Minute))
	})

	It("T-NETWORKING-002: the client Service has one of three types", func() {
		for _, t := range []string{"ClusterIP", "NodePort", "LoadBalancer"} {
			c := newCR(uniqueName("service"))
			c.Spec.Service.Type = t
			Expect(k8sClient.Create(ctx, c)).To(Succeed())
		}
		c := newCR(uniqueName("service"))
		c.Spec.Service.Type = "ExternalName"
		expectInvalid(k8sClient.Create(ctx, c), "spec.service.type")
	})

	It("T-API-005: only 1, 3 and 5 servers are accepted", func() {
		for _, n := range []int32{0, 2, 4, 6, 7} {
			cr := newCR(uniqueName("replicas"))
			cr.Spec.Replicas = n
			if n == 0 {
				u := &unstructured.Unstructured{}
				u.SetGroupVersionKind(natsv1alpha1.GroupVersion.WithKind("NatsServerCluster"))
				u.SetName(cr.Name)
				u.SetNamespace(testNamespace)
				Expect(unstructured.SetNestedField(u.Object, int64(0), "spec", "replicas")).To(Succeed())
				expectInvalid(k8sClient.Create(ctx, u), "spec.replicas")
				continue
			}
			expectInvalid(k8sClient.Create(ctx, cr), "spec.replicas")
		}
		for _, n := range []int32{1, 3, 5} {
			cr := newCR(uniqueName("replicas"))
			cr.Spec.Replicas = n
			Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		}

		name := uniqueName("replicas-update")
		Expect(k8sClient.Create(ctx, newCR(name))).To(Succeed())
		expectInvalid(updateSpec(name, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = 2 }), "spec.replicas")
		Expect(get(name).Spec.Replicas).To(Equal(int32(1)))
	})

	It("T-API-006: an unsupported version is rejected and supported versions are accepted", func() {
		cr := newCR(uniqueName("version"))
		cr.Spec.Version = "2.13.0"
		expectInvalid(k8sClient.Create(ctx, cr), "spec.version")

		for _, v := range []string{"2.14.6", "2.15.3"} {
			cr := newCR(uniqueName("version"))
			cr.Spec.Version = v
			Expect(k8sClient.Create(ctx, cr)).To(Succeed())
		}
	})

	It("T-API-007: storage fields cannot change after creation", func() {
		By("jetstream.enabled false to true")
		off := uniqueName("js-off")
		Expect(k8sClient.Create(ctx, newCR(off))).To(Succeed())
		expectInvalid(updateSpec(off, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.JetStream.Enabled = true }),
			"spec.jetstream.enabled is fixed at creation")

		By("jetstream.enabled true to false")
		on := uniqueName("js-on")
		Expect(k8sClient.Create(ctx, newJetStreamCR(on, 3))).To(Succeed())
		expectInvalid(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.JetStream.Enabled = false }),
			"spec.jetstream.enabled is fixed at creation")

		By("storage file to memory")
		expectInvalid(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) {
			c.Spec.JetStream.Storage = natsv1alpha1.StorageMemory
		}), "spec.jetstream.storage is immutable")

		By("storageClassName fast to slow")
		expectInvalid(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) {
			c.Spec.JetStream.FileStore.StorageClassName = ptr.To("slow")
		}), "storageClassName is immutable")

		By("storageClassName removed")
		expectInvalid(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) {
			c.Spec.JetStream.FileStore.StorageClassName = nil
		}), "storageClassName is immutable")

		By("fileStore.size 10Gi to 20Gi")
		expectInvalid(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) {
			c.Spec.JetStream.FileStore.Size = resource.MustParse("20Gi")
		}), "spec.jetstream.fileStore.size is immutable")

		By("the same fields are accepted on create")
		cr := newCR(uniqueName("js-create"))
		cr.Spec.JetStream.Enabled = true
		cr.Spec.JetStream.Storage = natsv1alpha1.StorageMemory
		cr.Spec.JetStream.FileStore.StorageClassName = ptr.To("slow")
		cr.Spec.JetStream.FileStore.Size = resource.MustParse("20Gi")
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())

		By("LIFECYCLE-011: 1 to 3 servers rejected while JetStream is enabled")
		single := uniqueName("js-single")
		Expect(k8sClient.Create(ctx, newJetStreamCR(single, 1))).To(Succeed())
		expectInvalid(updateSpec(single, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = 3 }),
			"spec.replicas cannot change between 1 and a larger value")
		expectInvalid(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = 1 }),
			"spec.replicas cannot change between 1 and a larger value")

		By("LIFECYCLE-011: 3 to 5 servers accepted while JetStream is enabled")
		Expect(updateSpec(on, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = 5 })).To(Succeed())

		By("LIFECYCLE-011: 1 to 3 servers accepted without JetStream")
		Expect(updateSpec(off, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = 3 })).To(Succeed())
	})

	It("T-API-008: a Secret reference has no namespace field", func() {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(natsv1alpha1.GroupVersion.WithKind("NatsServerCluster"))
		u.SetName(uniqueName("crossns"))
		u.SetNamespace(testNamespace)
		Expect(unstructured.SetNestedMap(u.Object, map[string]any{
			"name": "certs", "namespace": "other",
		}, "spec", "tls", "client", "secretRef")).To(Succeed())

		err := k8sClient.Create(ctx, u.DeepCopy(), client.FieldValidation("Strict"))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("namespace"))

		Expect(k8sClient.Create(ctx, u, client.FieldValidation("Ignore"))).To(Succeed())
		stored := get(u.GetName())
		Expect(stored.Spec.TLS.Client.SecretRef.Name).To(Equal("certs"))
		raw := &unstructured.Unstructured{}
		raw.SetGroupVersionKind(natsv1alpha1.GroupVersion.WithKind("NatsServerCluster"))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: u.GetName(), Namespace: testNamespace}, raw)).To(Succeed())
		_, found, _ := unstructured.NestedString(raw.Object, "spec", "tls", "client", "secretRef", "namespace")
		Expect(found).To(BeFalse())
	})

	It("T-API-009: status is a subresource and only spec changes increment generation", func() {
		name := uniqueName("status")
		Expect(k8sClient.Create(ctx, newCR(name))).To(Succeed())
		g0 := get(name).Generation

		Expect(updateSpec(name, func(c *natsv1alpha1.NatsServerCluster) { c.Spec.Replicas = 3 })).To(Succeed())
		g1 := get(name).Generation
		Expect(g1).To(Equal(g0 + 1))

		cr := get(name)
		cr.Status.Version = "2.15.3"
		Expect(k8sClient.Status().Update(ctx, cr)).To(Succeed())
		Expect(get(name).Generation).To(Equal(g1))
		Expect(get(name).Status.Version).To(Equal("2.15.3"))

		cr = get(name)
		cr.Status.Version = "9.9.9"
		Expect(k8sClient.Update(ctx, cr)).To(Succeed())
		Expect(get(name).Status.Version).To(Equal("2.15.3"))
	})

	It("T-API-011: a name longer than 52 characters is rejected", func() {
		expectInvalid(k8sClient.Create(ctx, newCR("a"+strings.Repeat("b", 52))), "metadata.name must have at most 52 characters")
		Expect(k8sClient.Create(ctx, newCR("a"+strings.Repeat("b", 51)))).To(Succeed())
	})

	It("T-API-011: a name that starts with a digit is rejected", func() {
		expectInvalid(k8sClient.Create(ctx, newCR("1abc")), "metadata.name must be a DNS label that starts with a letter")
		Expect(k8sClient.Create(ctx, newCR("a1-2"))).To(Succeed())
	})

	It("T-API-012: systemAccount and scaleDown are optional and acknowledge accepts only 1, 3, 5", func() {
		Expect(k8sClient.Create(ctx, newCR(uniqueName("optional")))).To(Succeed())

		cr := newCR(uniqueName("ack"))
		cr.Spec.ScaleDown = &natsv1alpha1.ScaleDownSpec{Acknowledge: ptr.To(int32(2))}
		expectInvalid(k8sClient.Create(ctx, cr), "spec.scaleDown.acknowledge")

		cr = newCR(uniqueName("ack"))
		cr.Spec.ScaleDown = &natsv1alpha1.ScaleDownSpec{Acknowledge: ptr.To(int32(3))}
		cr.Spec.SystemAccount = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "sys"}}
		Expect(k8sClient.Create(ctx, cr)).To(Succeed())
	})

	It("T-API-013: the CRD has the agreed kind, plural, short name and group", func() {
		c := crd()
		Expect(c.Spec.Group).To(Equal("nats.askripe.github.io"))
		Expect(c.Spec.Names.Kind).To(Equal("NatsServerCluster"))
		Expect(c.Spec.Names.Plural).To(Equal("natsserverclusters"))
		Expect(c.Spec.Names.ShortNames).To(ConsistOf("nsc"))
		Expect(c.Spec.Versions).To(HaveLen(1))
		Expect(c.Spec.Versions[0].Name).To(Equal("v1alpha1"))
		columns := map[string]string{}
		for _, p := range c.Spec.Versions[0].AdditionalPrinterColumns {
			columns[p.Name] = p.JSONPath
		}
		Expect(columns).To(Equal(map[string]string{"Ready": ".status.conditions[?(@.type=='Ready')].status",
			"Replicas": ".spec.replicas", "Version": ".status.version", "Age": ".metadata.creationTimestamp"}))
		Expect(schema.GroupVersion{Group: c.Spec.Group, Version: c.Spec.Versions[0].Name}).To(Equal(natsv1alpha1.GroupVersion))
	})
})
