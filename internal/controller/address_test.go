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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

// addressHealth records the hosts the operator reads.
type addressHealth struct {
	fakeHealth
	hmu   sync.Mutex
	hosts map[string]bool
}

func (a *addressHealth) Healthz(ctx context.Context, host, query string) health.Result {
	a.hmu.Lock()
	a.hosts[host] = true
	a.hmu.Unlock()
	return a.fakeHealth.Healthz(ctx, host, query)
}

var _ = Describe("Server addresses", func() {
	It("READINESS-008: servers are read by the IP of the current pod, and a pod without an IP is reported without a call", func() {
		ns := newNamespace()
		cr := makeCR(ns, "events", 3, true)
		r, _ := newReconciler(k8sClient)
		r.HostOf = nil
		ah := &addressHealth{hosts: map[string]bool{}}
		r.Health = ah
		ips := []string{"10.1.0.10", "10.1.0.11", ""}
		create := func(i int, ip string) {
			p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: render.PodName(cr, i), Namespace: ns, Labels: render.Labels(cr)}}
			p.Spec.Containers = []corev1.Container{{Name: "nats", Image: "nats"}}
			Expect(k8sClient.Create(ctx, p)).To(Succeed())
			if ip != "" {
				p.Status.Phase = corev1.PodRunning
				p.Status.PodIP, p.Status.PodIPs = ip, []corev1.PodIP{{IP: ip}}
				Expect(k8sClient.Status().Update(ctx, p)).To(Succeed())
			}
		}
		for i, ip := range ips {
			create(i, ip)
		}
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(ah.hosts).To(Equal(map[string]bool{"10.1.0.10": true, "10.1.0.11": true}))
		Expect(condition(ns, "events", CondDegraded).Message).To(ContainSubstring("events-2: " + noPodIP))

		By("a recreated pod is read at its new address at once")
		old := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "events-1", Namespace: ns}}
		Expect(k8sClient.Delete(ctx, old, client.GracePeriodSeconds(0))).To(Succeed())
		create(1, "10.1.0.99")
		ah.hosts = map[string]bool{}
		Expect(reconcileOnce(r, ns, "events")).To(Succeed())
		Expect(ah.hosts).To(Equal(map[string]bool{"10.1.0.10": true, "10.1.0.99": true}))
	})
})
