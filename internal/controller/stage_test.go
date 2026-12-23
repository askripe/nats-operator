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
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

// server is one simulated NATS process: what it loaded, and when.
type server struct {
	text, auth, ca string
	loads          int
	starts         int
}

// cluster stands in for the StatefulSet controller, kubelet, the reloader and NATS, which envtest
// does not have. It follows their documented behaviour: one pod is replaced per step, a server does
// not start with a configuration that names a file it has not mounted, and a reload is refused as a
// whole when such a file is missing or an option that needs a restart changed.
type cluster struct {
	fakeHealth
	ns, name string
	servers  map[string]*server
	sick     map[string]bool
	peers    []string
	remover  health.PeerRemover
	clock    time.Duration
	log      []string
}

func (c *cluster) now() time.Time { return fixedNow.Add(c.clock) }

func (c *cluster) Meta(_ context.Context, _ string) (health.MetaGroup, error) {
	return health.MetaGroup{Size: len(c.peers), Peers: c.peers}, nil
}

var filesOf = map[string]string{
	render.VolumeTLSClient: render.DirTLSClient + "/", render.VolumeTLSRoutes: render.DirTLSRoutes + "/",
	render.VolumeTLSCA: render.DirTLSCA + "/", render.VolumeAuth: "auth.conf",
}

// needsRestart cuts the options before the first reloadable one, which nats.conf starts with.
func needsRestart(text string) string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "client_advertise") || strings.HasPrefix(line, "tls {") ||
			strings.HasPrefix(line, "include") || strings.HasPrefix(line, "cluster {") {
			break
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func startCluster(replicas int32, spec func(*natsv1alpha1.NatsServerClusterSpec)) *cluster {
	ns := newNamespace()
	c := &cluster{ns: ns, name: "events", servers: map[string]*server{}, sick: map[string]bool{}}
	for i, n := range []string{"tls-a", "tls-b", "auth"} {
		Expect(k8sClient.Create(ctx, fullSecret(ns, n, certPEM(int64(i+1))))).To(Succeed())
	}
	cr := &natsv1alpha1.NatsServerCluster{ObjectMeta: metav1.ObjectMeta{Name: c.name, Namespace: ns}}
	cr.Spec.Replicas = replicas
	cr.Spec.JetStream.Enabled = true
	if spec != nil {
		spec(&cr.Spec)
	}
	Expect(k8sClient.Create(ctx, cr)).To(Succeed())
	c.settle()
	c.log = nil
	for _, s := range c.servers {
		s.starts = 0
	}
	return c
}

func (c *cluster) change(spec func(*natsv1alpha1.NatsServerClusterSpec)) {
	cr := getCR(c.ns, c.name)
	spec(&cr.Spec)
	Expect(k8sClient.Update(ctx, cr)).To(Succeed())
}

func (c *cluster) config() string {
	cm := &corev1.ConfigMap{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: c.ns, Name: c.name + "-config"}, cm)).To(Succeed())
	return cm.Data[render.ConfigFile]
}

func (c *cluster) secret(name, key string) string {
	s := &corev1.Secret{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: c.ns, Name: name}, s)).To(Succeed())
	return string(s.Data[key])
}

func (c *cluster) pods() []corev1.Pod {
	var l corev1.PodList
	Expect(k8sClient.List(ctx, &l, client.InNamespace(c.ns))).To(Succeed())
	return l.Items
}

// missingFile names a file of nats.conf that the pod does not mount.
func missingFile(text string, p *corev1.Pod) string {
	mounted := mountedSecrets(p.Spec.Volumes)
	for volume, file := range filesOf {
		if _, ok := mounted[volume]; !ok && strings.Contains(text, file) {
			return file
		}
	}
	return ""
}

func (c *cluster) load(p *corev1.Pod, s *server) {
	mounted := mountedSecrets(p.Spec.Volumes)
	s.text = c.config()
	s.auth, s.ca = "", ""
	if strings.Contains(s.text, "auth.conf") {
		s.auth = c.secret(mounted[render.VolumeAuth], "auth.conf")
	}
	if strings.Contains(s.text, render.DirTLSCA) {
		s.ca = c.secret(mounted[render.VolumeTLSCA], "ca.crt")
	}
	s.loads++
}

// reload is kubelet updating the files and the reloader signalling the servers.
func (c *cluster) reload(names ...string) {
	text := c.config()
	for _, p := range c.pods() {
		if len(names) > 0 && !slices.Contains(names, p.Name) {
			continue
		}
		s := c.servers[p.Name]
		next := *s
		if missingFile(text, &p) != "" || needsRestart(text) != needsRestart(s.text) {
			continue
		}
		c.load(&p, &next)
		if next.text != s.text || next.auth != s.auth || next.ca != s.ca {
			*s = next
		}
	}
}

// roll is one step of the StatefulSet controller: missing pods are created, and the highest pod at or
// above the partition that has an old template is replaced.
func (c *cluster) roll() {
	sts := &appsv1.StatefulSet{}
	if !exists(sts, c.ns, c.name) {
		return
	}
	update := TemplateHash(sts.Spec.Template)[:10]
	current := sts.Status.CurrentRevision
	if current == "" {
		current = update
	}
	byName := map[string]corev1.Pod{}
	for _, p := range c.pods() {
		byName[p.Name] = p
	}
	n := int(*sts.Spec.Replicas)
	replaced := false
	updated := int32(0)
	for i := n - 1; i >= 0; i-- {
		name := fmt.Sprintf("%s-%d", c.name, i)
		p, ok := byName[name]
		revision := p.Labels[appsv1.ControllerRevisionHashLabelKey]
		if ok && !replaced && i >= int(*sts.Spec.UpdateStrategy.RollingUpdate.Partition) && revision != update {
			Expect(k8sClient.Delete(ctx, &p, client.GracePeriodSeconds(0))).To(Succeed())
			c.log = append(c.log, "restart "+name)
			ok, replaced = false, true
		}
		if !ok {
			c.start(name, sts, update)
			revision = update
		}
		if revision == update {
			updated++
		}
	}
	if updated == int32(n) {
		current = update
	}
	sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation, Replicas: int32(n), ReadyReplicas: int32(n),
		UpdatedReplicas: updated, CurrentRevision: current, UpdateRevision: update}
	Expect(k8sClient.Status().Update(ctx, sts)).To(Succeed())
}

func (c *cluster) start(name string, sts *appsv1.StatefulSet, revision string) {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.ns, Labels: map[string]string{}}, Spec: *sts.Spec.Template.Spec.DeepCopy()}
	for k, v := range sts.Spec.Template.Labels {
		p.Labels[k] = v
	}
	p.Labels[appsv1.ControllerRevisionHashLabelKey] = revision
	for _, claim := range sts.Spec.VolumeClaimTemplates {
		p.Spec.Volumes = append(p.Spec.Volumes, corev1.Volume{Name: claim.Name})
	}
	Expect(missingFile(c.config(), p)).To(BeEmpty(), "%s would not start", name)
	Expect(k8sClient.Create(ctx, p)).To(Succeed())
	p.Status.Phase = corev1.PodRunning
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	Expect(k8sClient.Status().Update(ctx, p)).To(Succeed())
	s := c.servers[name]
	if s == nil {
		s = &server{}
		c.servers[name] = s
	}
	s.starts++
	c.load(p, s)
}

// step is one reconcile. After it, no running server may miss a file that nats.conf names.
func (c *cluster) step() {
	before := ""
	if exists(&corev1.ConfigMap{}, c.ns, c.name+"-config") {
		before = c.config()
	}
	// Every step is another operator instance: nothing may be kept in memory (RECONCILIATION-011).
	r, _ := newReconciler(k8sClient)
	r.Health, r.Now, r.Remover = c, c.now, c.remover
	Expect(reconcileOnce(r, c.ns, c.name)).To(Succeed())
	text := c.config()
	if text != before {
		c.log = append(c.log, "config")
	}
	for _, p := range c.pods() {
		Expect(missingFile(text, &p)).To(BeEmpty(), "nats.conf names a file %s does not mount", p.Name)
	}
}

func (c *cluster) done() bool {
	return condition(c.ns, c.name, CondReconciled).Status == metav1.ConditionTrue &&
		condition(c.ns, c.name, CondRolloutComplete).Status == metav1.ConditionTrue
}

func (c *cluster) settle() {
	for range 60 {
		c.step()
		if c.done() && len(c.servers) > 0 {
			return
		}
		c.roll()
		c.reload()
	}
	Fail("does not settle: " + condition(c.ns, c.name, CondReconciled).Message + " / " +
		condition(c.ns, c.name, CondRolloutComplete).Message + " / " + strings.Join(c.log, ", "))
}

func (c *cluster) restarts() int {
	n := 0
	for _, l := range c.log {
		if strings.HasPrefix(l, "restart") {
			n++
		}
	}
	return n
}

func (c *cluster) Healthz(_ context.Context, host, query string) health.Result {
	if c.sick[host] && query == "" {
		return health.Result{Reachable: true, Error: "HTTP 503: not current"}
	}
	if c.servers[host] == nil {
		return health.Result{Error: "no server"}
	}
	return health.Result{Reachable: true, OK: true}
}

func (c *cluster) Varz(_ context.Context, host string) (health.Varz, error) {
	s := c.servers[host]
	if s == nil {
		return health.Varz{}, errors.New("no server")
	}
	return health.Varz{Version: natsv1alpha1.DefaultVersion, ConfigDigest: hashOf(host, s.text, s.auth), ConfigLoadTime: strconv.Itoa(s.loads)}, nil
}

func (c *cluster) TLSSerial(_ context.Context, host string, port int, _ bool) (*big.Int, error) {
	dir, volume := render.DirTLSClient, render.VolumeTLSClient
	if port == render.PortCluster {
		dir, volume = render.DirTLSRoutes, render.VolumeTLSRoutes
	}
	if s := c.servers[host]; s == nil || !strings.Contains(s.text, dir) {
		return nil, errors.New("no TLS")
	}
	for _, p := range c.pods() {
		if p.Name == host {
			n, _ := new(big.Int).SetString(certSerial([]byte(c.secret(mountedSecrets(p.Spec.Volumes)[volume], "tls.crt"))), 10)
			return n, nil
		}
	}
	return nil, errors.New("no pod")
}

var _ = Describe("T-LIFECYCLE-016 order of a configuration change", func() {
	It("adds a Secret in two stages: every server mounts the files before nats.conf names them", func() {
		c := startCluster(3, nil)
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("tls-a"), CA: holder("tls-a")}
		})
		c.step()
		Expect(condition(c.ns, c.name, CondReconciled).Reason).To(Equal("ConfigurationPending"))
		Expect(condition(c.ns, c.name, CondReconciled).Message).To(ContainSubstring("waits until every server mounts"))
		c.settle()
		Expect(c.log).To(Equal([]string{"restart events-2", "restart events-1", "restart events-0", "config"}))
		Expect(c.config()).To(ContainSubstring(render.DirTLSRoutes))
	})

	It("adds a Secret to a single server with one restart", func() {
		c := startCluster(1, nil)
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.TLS = &natsv1alpha1.TLSSpec{Client: holder("tls-a")}
			s.Auth = holder("auth")
		})
		c.settle()
		Expect(c.log).To(Equal([]string{"restart events-0", "config"}))
	})

	It("removes a Secret in two stages: the volume goes after every server runs without its files", func() {
		c := startCluster(3, func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.TLS = &natsv1alpha1.TLSSpec{Client: holder("tls-a"), Routes: holder("tls-b"), CA: holder("tls-a")}
			s.Auth = holder("auth")
		})
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS = nil })
		c.step()
		Expect(c.config()).NotTo(ContainSubstring("tls {"))
		Expect(mountedSecrets(stsOf(c.ns, c.name).Spec.Template.Spec.Volumes)).To(HaveKeyWithValue(render.VolumeTLSRoutes, "tls-b"))
		c.reload("events-1")
		c.step()
		Expect(mountedSecrets(stsOf(c.ns, c.name).Spec.Template.Spec.Volumes)).To(HaveKey(render.VolumeTLSRoutes), "two servers still use it")
		c.settle()
		Expect(c.log).To(Equal([]string{"config", "restart events-2", "restart events-1", "restart events-0"}))
		Expect(mountedSecrets(stsOf(c.ns, c.name).Spec.Template.Spec.Volumes)).To(Equal(map[string]string{render.VolumeAuth: "auth"}))
	})

	It("restarts the servers twice when an optional listener names the client certificate", func() {
		c := startCluster(3, func(s *natsv1alpha1.NatsServerClusterSpec) { s.Listeners.Websocket.Enabled = true })
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS = &natsv1alpha1.TLSSpec{Client: holder("tls-a")} })
		c.settle()
		Expect(c.log).To(Equal([]string{"restart events-2", "restart events-1", "restart events-0", "config",
			"restart events-2", "restart events-1", "restart events-0"}))
		c.log = nil
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS = nil })
		c.settle()
		Expect(c.restarts()).To(Equal(6))
		Expect(c.log[0]).To(Equal("config"))
	})

	It("renames a Secret with one restart per server and no change of nats.conf", func() {
		c := startCluster(3, func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS = &natsv1alpha1.TLSSpec{Client: holder("tls-a")} })
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS.Client = holder("tls-b") })
		c.settle()
		Expect(c.log).To(Equal([]string{"restart events-2", "restart events-1", "restart events-0"}))
	})

	It("keeps options that need a restart out of nats.conf while the rollout is held, and credentials still reach the servers", func() {
		c := startCluster(3, func(s *natsv1alpha1.NatsServerClusterSpec) { s.Auth = holder("auth") })
		old := c.config()
		c.sick["events-0"] = true
		c.step()
		Expect(condition(c.ns, c.name, CondDegraded).Status).To(Equal(metav1.ConditionTrue))
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.LameDuck.Duration = metav1.Duration{Duration: 60e9}
			s.Advertise.ClientAdvertise = "nats.example.com:4222"
		})
		c.step()
		Expect(condition(c.ns, c.name, CondRolloutComplete).Reason).To(Equal("RolloutBlocked"))
		Expect(condition(c.ns, c.name, CondReconciled).Message).To(ContainSubstring("options that need a restart wait"))
		Expect(needsRestart(c.config())).To(Equal(needsRestart(old)))
		Expect(c.config()).To(ContainSubstring("nats.example.com"), "a reloadable option is written")

		sec := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: c.ns, Name: "auth"}, sec)).To(Succeed())
		sec.Data["auth.conf"] = []byte("authorization { token: new }")
		Expect(k8sClient.Update(ctx, sec)).To(Succeed())
		c.step()
		c.reload()
		c.step()
		for _, s := range c.servers {
			Expect(s.auth).To(ContainSubstring("new"))
			Expect(s.starts).To(BeZero())
		}

		c.sick = map[string]bool{}
		c.settle()
		Expect(c.restarts()).To(Equal(3))
		Expect(c.config()).To(ContainSubstring(`lame_duck_duration: "1m0s"`))
	})

	It("waits for a missing Secret without naming its files", func() {
		c := startCluster(3, nil)
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("later")} })
		c.step()
		Expect(c.config()).NotTo(ContainSubstring("tls {"))
		Expect(condition(c.ns, c.name, CondReconciled).Reason).To(Equal("SecretNotFound"))
		Expect(condition(c.ns, c.name, CondRolloutComplete).Reason).To(Equal("RolloutBlocked"))
		Expect(k8sClient.Create(ctx, fullSecret(c.ns, "later", certPEM(9)))).To(Succeed())
		c.settle()
		Expect(c.log).To(Equal([]string{"restart events-2", "restart events-1", "restart events-0", "config"}))
	})
})

var _ = Describe("T-SECURITY-007 change of a CA", func() {
	update := func(c *cluster, name, key, value string) {
		sec := &corev1.Secret{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: c.ns, Name: name}, sec)).To(Succeed())
		sec.Data[key] = []byte(value)
		Expect(k8sClient.Update(ctx, sec)).To(Succeed())
	}
	applied := func(c *cluster, name string) bool {
		for _, s := range getCR(c.ns, c.name).Status.Secrets {
			if s.Name == name {
				return s.AppliedResourceVersion == s.ObservedResourceVersion
			}
		}
		return false
	}
	for what, spec := range map[string]func(*natsv1alpha1.NatsServerClusterSpec){
		"in its own Secret": func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("tls-a"), CA: holder("tls-b")}
		},
		"in the Secret of the certificate": func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("tls-b"), CA: holder("tls-b")}
		},
	} {
		It("is applied only when every server loaded its configuration again, "+what, func() {
			c := startCluster(3, spec)
			Expect(applied(c, "tls-b")).To(BeTrue())
			update(c, "tls-b", "ca.crt", "a and b")
			c.step()
			c.reload("events-0", "events-1")
			c.step()
			Expect(applied(c, "tls-b")).To(BeFalse(), "events-2 has the old CA")
			Expect(condition(c.ns, c.name, CondReconciled).Reason).To(Equal("SecretRotationPending"))
			c.reload("events-2")
			c.step()
			Expect(applied(c, "tls-b")).To(BeTrue())
			Expect(c.done()).To(BeTrue())
			Expect(c.restarts()).To(BeZero())
		})
	}

	It("is not applied while the servers still have to load the nats.conf that names it", func() {
		c := startCluster(3, func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("tls-a")} })
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.TLS.CA = holder("tls-b") })
		for !strings.Contains(c.config(), "ca_file") {
			c.step()
			Expect(applied(c, "tls-b")).To(BeFalse())
			if !strings.Contains(c.config(), "ca_file") {
				c.roll()
			}
		}
		c.settle()
		Expect(applied(c, "tls-b")).To(BeTrue())
	})

	It("does not wait for servers that loaded a change while no operator was running", func() {
		c := startCluster(3, func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.TLS = &natsv1alpha1.TLSSpec{Routes: holder("tls-a"), CA: holder("tls-b")}
			s.Auth = holder("auth")
		})
		update(c, "tls-b", "ca.crt", "a and b")
		update(c, "auth", "auth.conf", "authorization { token: new }")
		c.reload()
		c.step()
		Expect(applied(c, "tls-b")).To(BeTrue())
		Expect(applied(c, "auth")).To(BeTrue())
		Expect(c.done()).To(BeTrue())
	})
})

var _ = Describe("T-RECONCILIATION-011 another operator instance", func() {
	It("keeps the start time of a rollout step", func() {
		c := startCluster(3, nil)
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) { s.Image = "nats:other" })
		c.step()
		c.roll()
		c.step()
		c.roll()
		Expect(c.log).To(Equal([]string{"restart events-2", "restart events-1"}))
		p := &corev1.Pod{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: c.ns, Name: "events-1"}, p)).To(Succeed())
		p.Status.Conditions[0].Status = corev1.ConditionFalse
		Expect(k8sClient.Status().Update(ctx, p)).To(Succeed())
		c.clock = 9 * time.Minute
		c.step()
		Expect(condition(c.ns, c.name, CondRolloutComplete).Reason).To(Equal("RollingUpdate"))
		c.clock = 11 * time.Minute
		c.step()
		got := condition(c.ns, c.name, CondRolloutComplete)
		Expect(got.Reason).To(Equal("RolloutBlocked"))
		Expect(got.Message).To(ContainSubstring("events-1 not ready and healthy within 10m0s"))
	})

	It("continues a peer removal and does not repeat the request early", func() {
		c := startCluster(5, nil)
		rm := &fakeRemover{}
		c.remover = rm
		c.peers = []string{"events-0", "events-1", "events-2", "events-3", "events-4"}
		Expect(k8sClient.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sys", Namespace: c.ns},
			Data: map[string][]byte{"user": []byte("admin"), "password": []byte("s3cret")}})).To(Succeed())
		c.change(func(s *natsv1alpha1.NatsServerClusterSpec) {
			s.Replicas = 3
			s.ScaleDown = &natsv1alpha1.ScaleDownSpec{Acknowledge: ptr.To(int32(3))}
			s.SystemAccount = holder("sys")
		})
		c.step()
		Expect(condition(c.ns, c.name, CondRolloutComplete).Message).To(Equal("waiting for pods to terminate: events-3, events-4"))
		for _, n := range []string{"events-3", "events-4"} {
			Expect(k8sClient.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: c.ns}}, client.GracePeriodSeconds(0))).To(Succeed())
			delete(c.servers, n)
		}
		c.step()
		c.clock = 50 * time.Second
		c.step()
		Expect(rm.calls).To(HaveLen(1))
		c.clock = 61 * time.Second
		c.step()
		Expect(rm.calls).To(HaveLen(2), "sent again after 60 seconds")
		Expect(rm.calls[1]).To(HaveSuffix(" events-4"))
		c.peers = c.peers[:4]
		c.step()
		Expect(rm.calls[2]).To(HaveSuffix(" events-3"))
		c.peers = c.peers[:3]
		c.step()
		Expect(condition(c.ns, c.name, CondRolloutComplete).Reason).NotTo(Equal("PeerRemovalPending"))
	})
})
