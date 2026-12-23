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
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

func stsOf(ns, name string) *appsv1.StatefulSet {
	s := &appsv1.StatefulSet{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, s)).To(Succeed())
	return s
}

// restricted sets the two security fields to the values the README of the chart gives for the Pod
// Security level restricted.
func restricted(c *natsv1alpha1.NatsServerCluster) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "charts", "nats-operator", "README.md"))
	Expect(err).NotTo(HaveOccurred())
	_, rest, ok := strings.Cut(string(readme), "Pod Security level `restricted` admits")
	Expect(ok).To(BeTrue())
	_, rest, _ = strings.Cut(rest, "```yaml\n")
	block, _, _ := strings.Cut(rest, "```")
	var values struct {
		Spec natsv1alpha1.NatsServerClusterSpec
	}
	Expect(yaml.UnmarshalStrict([]byte(block), &values)).To(Succeed())
	Expect(values.Spec.PodSecurityContext).NotTo(BeNil())
	Expect(values.Spec.SecurityContext).NotTo(BeNil())
	c.Spec.PodSecurityContext, c.Spec.SecurityContext = values.Spec.PodSecurityContext, values.Spec.SecurityContext
}

var _ = Describe("T-LIFECYCLE-019 server pod", func() {
	It("stores every field and applies it without a repeated write", func() {
		ns := newNamespace()
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.Replicas = 3
		c.Spec.Resources = &corev1.ResourceRequirements{
			Requests: corev1.ResourceList{"cpu": resource.MustParse("1000m"), "memory": resource.MustParse("1024Mi")},
			Limits:   corev1.ResourceList{"memory": resource.MustParse("1Gi")},
		}
		c.Spec.NodeSelector = map[string]string{"disk": "ssd"}
		c.Spec.Tolerations = []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}}
		c.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "zone", Operator: corev1.NodeSelectorOpExists}}}},
		}}}
		c.Spec.ImagePullSecrets = []natsv1alpha1.SecretReference{{Name: "registry"}}
		restricted(c)
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		r, _ := newReconciler(k8sClient)
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		s := stsOf(ns, "events")
		pod := s.Spec.Template.Spec
		Expect(pod.Containers[0].Resources.Requests.Cpu().Cmp(resource.MustParse("1"))).To(BeZero())
		Expect(pod.Containers[0].Env).To(ContainElement(corev1.EnvVar{Name: "GOMEMLIMIT", Value: "858993459"}))
		Expect(pod.NodeSelector).To(HaveKeyWithValue("disk", "ssd"))
		Expect(pod.Tolerations).To(HaveLen(1))
		Expect(pod.Affinity.NodeAffinity).NotTo(BeNil())
		Expect(pod.ImagePullSecrets).To(ConsistOf(corev1.LocalObjectReference{Name: "registry"}))
		Expect(pod.TopologySpreadConstraints).To(HaveLen(1))
		Expect(condition(ns, "events", CondReconciled).Reason).To(Equal("Applied"), "a missing pull Secret is not a missing referenced Secret")

		for range 3 {
			Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		}
		Expect(stsOf(ns, "events").ResourceVersion).To(Equal(s.ResourceVersion))
	})

	It("is admitted at the Pod Security level restricted with the two security fields only", func() {
		ns := newNamespace()
		n := &corev1.Namespace{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ns}, n)).To(Succeed())
		n.Labels["pod-security.kubernetes.io/enforce"] = "restricted"
		Expect(k8sClient.Update(ctx, n)).To(Succeed())

		create := func(name string, change func(*natsv1alpha1.NatsServerCluster)) error {
			c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
			change(c)
			Expect(k8sClient.Create(ctx, c)).To(Succeed())
			r, _ := newReconciler(k8sClient)
			Expect(reconcileOnce(r, ns, name)).To(Succeed())
			t := stsOf(ns, name).Spec.Template
			return k8sClient.Create(ctx, &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: ns, Labels: t.Labels}, Spec: t.Spec})
		}
		err := create("plain", func(*natsv1alpha1.NatsServerCluster) {})
		Expect(apierrors.IsForbidden(err)).To(BeTrue(), "%v", err)
		Expect(err.Error()).To(ContainSubstring(`violates PodSecurity "restricted`))
		Expect(create("secure", restricted)).To(Succeed())
	})

	It("rejects a pull Secret reference without a name", func() {
		ns := newNamespace()
		c := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: "events", Namespace: ns}}
		c.Spec.ImagePullSecrets = []natsv1alpha1.SecretReference{{Name: ""}}
		Expect(apierrors.IsInvalid(k8sClient.Create(ctx, c))).To(BeTrue())
	})
})
