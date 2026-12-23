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

package render

import (
	"crypto/x509"
	"regexp"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

func cr(name string, replicas int32) *natsv1alpha1.NatsServerCluster {
	c := &natsv1alpha1.NatsServerCluster{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "app-a", UID: types.UID("uid-1")},
	}
	c.Spec.Replicas = replicas
	c.Spec.Version = natsv1alpha1.DefaultVersion
	c.Spec.Service.Type = "ClusterIP"
	c.Spec.JetStream.Storage = natsv1alpha1.StorageFile
	c.Spec.JetStream.FileStore.Size = resource.MustParse("10Gi")
	c.Spec.JetStream.MemoryStore.Size = resource.MustParse("1Gi")
	c.Spec.JetStream.FileStore.Retention.WhenDeleted = natsv1alpha1.RetentionRetain
	c.Spec.JetStream.FileStore.Retention.WhenScaled = natsv1alpha1.RetentionRetain
	c.Spec.LameDuck.GracePeriod = metav1.Duration{Duration: 10 * time.Second}
	c.Spec.LameDuck.Duration = metav1.Duration{Duration: 30 * time.Second}
	return c
}

func jsCR(name string, replicas int32) *natsv1alpha1.NatsServerCluster {
	c := cr(name, replicas)
	c.Spec.JetStream.Enabled = true
	return c
}

func sts(c *natsv1alpha1.NatsServerCluster) *appsv1.StatefulSet {
	return StatefulSet(c, RenderConfig(c), DefaultOptions(), 0)
}

func container(s *appsv1.StatefulSet, name string) corev1.Container {
	for _, c := range s.Spec.Template.Spec.Containers {
		if c.Name == name {
			return c
		}
	}
	panic("no container " + name)
}

func portNumbers(ports []corev1.ServicePort) map[int32]corev1.ServicePort {
	m := map[int32]corev1.ServicePort{}
	for _, p := range ports {
		m[p.Port] = p
	}
	return m
}

func mustContain(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("missing %q in:\n%s", want, text)
	}
}

func mustNotContain(t *testing.T, text, unwanted string) {
	t.Helper()
	if strings.Contains(text, unwanted) {
		t.Fatalf("unexpected %q in:\n%s", unwanted, text)
	}
}

func TestAPI013NamesAndLabels(t *testing.T) {
	c := jsCR("events", 3)
	s := sts(c)
	if s.Name != "events" || ClientService(c).Name != "events" || PodDisruptionBudget(c).Name != "events" {
		t.Fatal("StatefulSet, client Service and PDB must be named events")
	}
	if HeadlessService(c).Name != "events-headless" || ConfigMap(c, RenderConfig(c)).Name != "events-config" {
		t.Fatal("headless Service and ConfigMap names")
	}
	if s.Spec.VolumeClaimTemplates[0].Name != "js" || PVCName(c, 2) != "js-events-2" {
		t.Fatal("claim template js, PVC js-events-2")
	}
	want := map[string]string{
		"app.kubernetes.io/name":       "nats",
		"app.kubernetes.io/instance":   "events",
		"app.kubernetes.io/managed-by": "nats-operator",
	}
	for _, labels := range []map[string]string{s.Labels, ClientService(c).Labels, HeadlessService(c).Labels,
		ConfigMap(c, RenderConfig(c)).Labels, PodDisruptionBudget(c).Labels} {
		for k, v := range want {
			if labels[k] != v {
				t.Fatalf("label %s=%s missing in %v", k, v, labels)
			}
		}
	}
	if s.Spec.VolumeClaimTemplates[0].Labels[LabelClusterUID] != "uid-1" {
		t.Fatal("claim template must carry the cluster-uid label")
	}
}

func TestNetworking002ClientService(t *testing.T) {
	c := cr("events", 3)
	c.Spec.Listeners.Websocket.Enabled = true
	c.Spec.Listeners.Leafnodes.Enabled = true
	p := portNumbers(ClientService(c).Spec.Ports)
	if _, ok := p[PortCluster]; ok {
		t.Fatal("client Service must not expose 6222")
	}
	if _, ok := p[PortMonitor]; ok {
		t.Fatal("client Service must not expose 8222")
	}
	if p[PortClient].Name != "nats" || *p[PortClient].AppProtocol != "tcp" {
		t.Fatal("port 4222 named nats with appProtocol tcp")
	}
	if *p[PortWebsocket].AppProtocol != "http" || *p[PortLeafnodes].AppProtocol != "tcp" {
		t.Fatal("websocket http, leafnodes tcp without TLS")
	}

	c.Spec.TLS = &natsv1alpha1.TLSSpec{Client: &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "certs"}}}
	p = portNumbers(ClientService(c).Spec.Ports)
	if *p[PortClient].AppProtocol != "tls" || *p[PortWebsocket].AppProtocol != "https" || *p[PortLeafnodes].AppProtocol != "tls" {
		t.Fatal("appProtocol with client TLS")
	}
	if ClientService(c).Spec.Type != corev1.ServiceTypeClusterIP {
		t.Fatal("service type")
	}
}

func TestNetworking003HeadlessService(t *testing.T) {
	h := HeadlessService(cr("events", 3))
	if h.Spec.ClusterIP != corev1.ClusterIPNone || !h.Spec.PublishNotReadyAddresses {
		t.Fatal("headless with not-ready addresses")
	}
	p := portNumbers(h.Spec.Ports)
	for _, n := range []int32{PortClient, PortCluster, PortMonitor} {
		if _, ok := p[n]; !ok {
			t.Fatalf("headless must expose %d", n)
		}
	}
	if sts(cr("events", 3)).Spec.ServiceName != "events-headless" {
		t.Fatal("serviceName")
	}
}

func TestNetworking004Routes(t *testing.T) {
	text := RenderConfig(cr("events", 3)).Text
	mustContain(t, text, "server_name: $SERVER_NAME")
	mustContain(t, text, `name: "events"`)
	mustContain(t, text, "port: 6222")
	for _, r := range []string{
		"nats://events-0.events-headless:6222",
		"nats://events-1.events-headless:6222",
		"nats://events-2.events-headless:6222",
	} {
		mustContain(t, text, r)
	}
	mustNotContain(t, text, "events-3")

	c := cr("events", 3)
	c.Spec.TLS = &natsv1alpha1.TLSSpec{Routes: &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "rt"}}}
	mustContain(t, RenderConfig(c).Text, "tls://events-0.events-headless:6222")

	env := container(sts(cr("events", 3)), "nats").Env
	if env[0].ValueFrom.FieldRef.FieldPath != "metadata.name" || env[1].Value != "$(POD_NAME)" {
		t.Fatal("SERVER_NAME from the pod name")
	}
}

func TestNetworking005SingleServer(t *testing.T) {
	c := cr("solo", 1)
	mustNotContain(t, RenderConfig(c).Text, "cluster {")
	if _, ok := portNumbers(HeadlessService(c).Spec.Ports)[PortCluster]; ok {
		t.Fatal("headless must not expose 6222 for one server")
	}
	if _, ok := portNumbers(ClientService(c).Spec.Ports)[PortCluster]; ok {
		t.Fatal("client must not expose 6222")
	}
	if PodDisruptionBudget(c) != nil {
		t.Fatal("no PDB for one server")
	}
}

func TestNetworking006Advertise(t *testing.T) {
	c := cr("events", 3)
	mustContain(t, RenderConfig(c).Text, "no_advertise: true")
	c.Spec.Advertise.ClientURLs = true
	mustContain(t, RenderConfig(c).Text, "no_advertise: false")
	c.Spec.Advertise.ClientAdvertise = "nats.example.com:4222"
	mustContain(t, RenderConfig(c).Text, `client_advertise: "nats.example.com:4222"`)
}

func TestStorage003FileStore(t *testing.T) {
	c := jsCR("events", 3)
	c.Spec.JetStream.FileStore.StorageClassName = ptr.To("fast")
	s := sts(c)
	if len(s.Spec.VolumeClaimTemplates) != 1 {
		t.Fatal("one claim template")
	}
	pvc := s.Spec.VolumeClaimTemplates[0]
	if pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce || *pvc.Spec.StorageClassName != "fast" ||
		pvc.Spec.Resources.Requests.Storage().Cmp(resource.MustParse("10Gi")) != 0 {
		t.Fatal("claim template access mode, class, size")
	}
	found := false
	for _, m := range container(s, "nats").VolumeMounts {
		if m.Name == "js" && m.MountPath == "/data" {
			found = true
		}
	}
	if !found {
		t.Fatal("js mounted at /data")
	}
	text := RenderConfig(c).Text
	mustContain(t, text, `store_dir: "/data"`)
	mustContain(t, text, "max_file_store: 10737418240")

	c.Spec.JetStream.FileStore.StorageClassName = nil
	if sts(c).Spec.VolumeClaimTemplates[0].Spec.StorageClassName != nil {
		t.Fatal("empty class means the cluster default")
	}
}

func TestStorage004MemoryStore(t *testing.T) {
	c := jsCR("events", 3)
	c.Spec.JetStream.Storage = natsv1alpha1.StorageMemory
	if len(sts(c).Spec.VolumeClaimTemplates) != 0 {
		t.Fatal("no claim template for memory storage")
	}
	text := RenderConfig(c).Text
	mustContain(t, text, "max_file_store: 0")
	mustContain(t, text, "max_memory_store: 1073741824")
}

func TestReadiness010Probes(t *testing.T) {
	n := container(sts(cr("events", 3)), "nats")
	check := func(p *corev1.Probe, path string, period, failures int32) {
		t.Helper()
		if p.HTTPGet.Path != path || p.HTTPGet.Port.StrVal != "monitor" || p.PeriodSeconds != period || p.FailureThreshold != failures {
			t.Fatalf("probe %+v", p)
		}
	}
	check(n.StartupProbe, "/healthz", 10, 90)
	check(n.ReadinessProbe, "/healthz?js-server-only=true", 10, 3)
	check(n.LivenessProbe, "/healthz?js-server-only=true", 30, 3)
	for _, p := range []*corev1.Probe{n.StartupProbe, n.ReadinessProbe, n.LivenessProbe} {
		if strings.Contains(p.HTTPGet.Path, "js-enabled-only") {
			t.Fatal("no probe uses js-enabled-only by default")
		}
	}

	opts := DefaultOptions()
	opts.Probes.Liveness.PeriodSeconds = 60
	n = container(StatefulSet(cr("events", 3), RenderConfig(cr("events", 3)), opts, 0), "nats")
	check(n.LivenessProbe, "/healthz?js-server-only=true", 60, 3)
}

func TestLifecycle007GracefulShutdown(t *testing.T) {
	s := sts(cr("events", 3))
	n := container(s, "nats")
	if strings.Join(n.Lifecycle.PreStop.Exec.Command, " ") != "nats-server -sl=ldm=/var/run/nats/nats.pid" {
		t.Fatal("preStop lame duck")
	}
	text := RenderConfig(cr("events", 3)).Text
	mustContain(t, text, `lame_duck_grace_period: "10s"`)
	mustContain(t, text, `lame_duck_duration: "30s"`)
	mustContain(t, text, `pid_file: "/var/run/nats/nats.pid"`)
	if *s.Spec.Template.Spec.TerminationGracePeriodSeconds < 60 {
		t.Fatal("termination grace >= 10 + 30 + 20")
	}
}

func TestLifecycle013Retention(t *testing.T) {
	c := jsCR("events", 3)
	if sts(c).Spec.PersistentVolumeClaimRetentionPolicy != nil {
		t.Fatal("Retain/Retain is the Kubernetes default: no field")
	}
	c.Spec.JetStream.FileStore.Retention.WhenDeleted = natsv1alpha1.RetentionDelete
	p := sts(c).Spec.PersistentVolumeClaimRetentionPolicy
	if p == nil || p.WhenDeleted != appsv1.DeletePersistentVolumeClaimRetentionPolicyType || p.WhenScaled != appsv1.RetainPersistentVolumeClaimRetentionPolicyType {
		t.Fatalf("Delete/Retain: %v", p)
	}
	c.Spec.JetStream.FileStore.Retention.WhenScaled = natsv1alpha1.RetentionDelete
	p = sts(c).Spec.PersistentVolumeClaimRetentionPolicy
	if p == nil || p.WhenDeleted != appsv1.DeletePersistentVolumeClaimRetentionPolicyType || p.WhenScaled != appsv1.DeletePersistentVolumeClaimRetentionPolicyType {
		t.Fatal("Delete/Delete")
	}
	c.Spec.JetStream.FileStore.Retention.WhenDeleted = natsv1alpha1.RetentionRetain
	p = sts(c).Spec.PersistentVolumeClaimRetentionPolicy
	if p == nil || p.WhenDeleted != appsv1.RetainPersistentVolumeClaimRetentionPolicyType || p.WhenScaled != appsv1.DeletePersistentVolumeClaimRetentionPolicyType {
		t.Fatal("Retain/Delete")
	}
	old := DefaultOptions()
	old.PVCRetentionUnsupported = true
	if StatefulSet(c, RenderConfig(c), old, 0).Spec.PersistentVolumeClaimRetentionPolicy != nil {
		t.Fatal("no field on an API server that drops it")
	}
	if !RetentionNotApplied(c, old) || RetentionNotApplied(c, DefaultOptions()) || RetentionNotApplied(jsCR("events", 3), old) {
		t.Fatal("RetentionNotApplied")
	}
}

func TestLifecycle016MountsAndRestartHash(t *testing.T) {
	c := jsCR("events", 3)
	c.Spec.TLS = &natsv1alpha1.TLSSpec{
		Client: &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-tls"}},
		CA:     &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-ca"}},
	}
	c.Spec.Auth = &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-auth"}}
	s := sts(c)
	for _, ct := range s.Spec.Template.Spec.Containers {
		for _, m := range ct.VolumeMounts {
			if m.SubPath != "" || m.SubPathExpr != "" {
				t.Fatalf("container %s mounts %s with subPath", ct.Name, m.Name)
			}
		}
	}
	secrets := map[string]bool{}
	for _, v := range s.Spec.Template.Spec.Volumes {
		if v.Secret != nil {
			secrets[v.Secret.SecretName] = true
		}
	}
	for _, n := range []string{"events-tls", "events-ca", "events-auth"} {
		if !secrets[n] {
			t.Fatalf("secret %s must be a volume", n)
		}
	}
	mustContain(t, RenderConfig(c).Text, "include ../nats-auth/auth.conf")
	args := strings.Join(container(s, "reloader").Args, " ")
	for _, f := range []string{"/etc/nats-certs/nats/tls.crt", "/etc/nats-certs/nats/tls.key", "/etc/nats-ca-cert/ca.crt", "/etc/nats-auth/auth.conf"} {
		mustContain(t, args, f)
	}

	if p := s.Spec.Template.Spec.ShareProcessNamespace; p == nil || !*p {
		t.Fatal("the reloader signals the NATS process by PID: the pod must share the process namespace")
	}

	base := RestartHash(RenderConfig(cr("events", 3)))
	more := cr("events", 5)
	if RestartHash(RenderConfig(more)) != base {
		t.Fatal("a route change from 3 to 5 servers is reloadable and must keep the restart hash")
	}
	adv := cr("events", 3)
	adv.Spec.Advertise.ClientAdvertise = "nats.example.com:4222"
	if RestartHash(RenderConfig(adv)) != base {
		t.Fatal("client_advertise is reloadable")
	}
	urls := cr("events", 3)
	urls.Spec.Advertise.ClientURLs = true
	if RestartHash(RenderConfig(urls)) == base {
		t.Fatal("no_advertise reaches clients only after a restart")
	}
	ld := cr("events", 3)
	ld.Spec.LameDuck.Duration = metav1.Duration{Duration: time.Minute}
	if RestartHash(RenderConfig(ld)) == base {
		t.Fatal("lame_duck_duration needs a restart")
	}
	ws := cr("events", 3)
	ws.Spec.Listeners.Websocket.Enabled = true
	if RestartHash(RenderConfig(ws)) == base {
		t.Fatal("enabling a listener needs a restart")
	}
	if RestartHash(RenderConfig(cr("events", 1))) == base {
		t.Fatal("adding the cluster listener needs a restart")
	}
	if s.Spec.Template.Annotations[AnnotationRestartHash] != RestartHash(RenderConfig(c)) {
		t.Fatal("pod template carries the restart hash")
	}
}

func TestLifecycle018PodManagement(t *testing.T) {
	s := sts(cr("events", 3))
	if s.Spec.PodManagementPolicy != appsv1.ParallelPodManagement {
		t.Fatal("Parallel")
	}
	if s.Spec.UpdateStrategy.Type != appsv1.RollingUpdateStatefulSetStrategyType || s.Spec.UpdateStrategy.RollingUpdate.MaxUnavailable != nil {
		t.Fatal("RollingUpdate without maxUnavailable (DECISION-19)")
	}
}

func TestImage(t *testing.T) {
	c := cr("events", 3)
	if Image(c, DefaultOptions()) != "nats:2.15.3-alpine" {
		t.Fatal("default image")
	}
	c.Spec.Image = "registry.example.com/nats:custom"
	if Image(c, DefaultOptions()) != "registry.example.com/nats:custom" {
		t.Fatal("spec.image overrides")
	}
}

func certCR(replicas int32) *natsv1alpha1.NatsServerCluster {
	c := cr("events", replicas)
	c.Spec.TLS = &natsv1alpha1.TLSSpec{CertManager: &natsv1alpha1.CertManagerSpec{
		Enabled: true, IssuerRef: natsv1alpha1.IssuerReference{Name: "internal-ca", Kind: "ClusterIssuer"}}}
	return c
}

func TestSecurity012Certificate(t *testing.T) {
	c := certCR(3)
	u := Certificate(c)
	if u == nil || u.GetName() != "events-tls" || u.GetNamespace() != "app-a" || u.GetAPIVersion() != "cert-manager.io/v1" {
		t.Fatalf("certificate %v", u)
	}
	spec := u.Object["spec"].(map[string]any)
	if spec["secretName"] != "events-tls" {
		t.Fatal("secretName")
	}
	ref := spec["issuerRef"].(map[string]any)
	if ref["name"] != "internal-ca" || ref["kind"] != "ClusterIssuer" || ref["group"] != "cert-manager.io" {
		t.Fatalf("issuerRef %v", ref)
	}
	names := spec["dnsNames"].([]any)
	want := []any{"events", "events.app-a", "events.app-a.svc", "*.events-headless", "*.events-headless.app-a.svc"}
	if len(names) != len(want) {
		t.Fatalf("dnsNames %v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("dnsNames %v", names)
		}
	}
	if u.GetLabels()[LabelInstance] != "events" {
		t.Fatal("labels")
	}
	if Certificate(cr("events", 3)) != nil {
		t.Fatal("no Certificate without certManager")
	}
	c.Spec.TLS.CertManager.IssuerRef.Kind = ""
	if Certificate(c).Object["spec"].(map[string]any)["issuerRef"].(map[string]any)["kind"] != "Issuer" {
		t.Fatal("default kind Issuer")
	}

	text := RenderConfig(certCR(3)).Text
	mustContain(t, text, `cert_file: "/etc/nats-certs/nats/tls.crt"`)
	mustContain(t, text, `cert_file: "/etc/nats-certs/cluster/tls.crt"`)
	mustContain(t, text, `ca_file: "/etc/nats-ca-cert/ca.crt"`)
	mustContain(t, text, "tls://events-0.events-headless:6222")
	s := sts(certCR(3))
	vols := map[string]string{}
	for _, v := range s.Spec.Template.Spec.Volumes {
		if v.Secret != nil {
			vols[v.Name] = v.Secret.SecretName
		}
	}
	for _, n := range []string{"tls-client", "tls-routes", "tls-ca"} {
		if vols[n] != "events-tls" {
			t.Fatalf("volume %s from events-tls: %v", n, vols)
		}
	}
	if *ClientService(certCR(3)).Spec.Ports[0].AppProtocol != "tls" {
		t.Fatal("client appProtocol tls")
	}
	single := sts(certCR(1))
	for _, v := range single.Spec.Template.Spec.Volumes {
		if v.Name == "tls-routes" {
			t.Fatal("no route certificate for one server")
		}
	}
}

func TestSecurity002ClientTLS(t *testing.T) {
	c := cr("events", 3)
	c.Spec.TLS = &natsv1alpha1.TLSSpec{
		Client: &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-tls"}},
		Routes: &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-routes"}},
		CA:     &natsv1alpha1.SecretRefHolder{SecretRef: natsv1alpha1.SecretReference{Name: "events-ca"}},
	}
	s := sts(c)
	byVolume := map[string]string{}
	for _, v := range s.Spec.Template.Spec.Volumes {
		if v.Secret != nil {
			byVolume[v.Name] = v.Secret.SecretName
		}
	}
	dirs := map[string]string{}
	for _, m := range container(s, "nats").VolumeMounts {
		if n := byVolume[m.Name]; n != "" {
			dirs[n] = m.MountPath
		}
	}
	text := RenderConfig(c).Text
	for _, n := range []string{"events-tls", "events-routes"} {
		if dirs[n] == "" {
			t.Fatalf("secret %s is not mounted into the server", n)
		}
		mustContain(t, text, "cert_file: \""+dirs[n]+"/tls.crt\"")
		mustContain(t, text, "key_file: \""+dirs[n]+"/tls.key\"")
	}
	mustContain(t, text, "ca_file: \""+dirs["events-ca"]+"/ca.crt\"")
	mustContain(t, text, "tls://events-0.events-headless:6222")
}

// TestSecurity012RouteNames checks that the requested certificate covers the host names of the
// routes: a server verifies the certificate of the other server against the route URL.
func TestSecurity012RouteNames(t *testing.T) {
	c := cr("events", 3)
	c.Spec.TLS = &natsv1alpha1.TLSSpec{CertManager: &natsv1alpha1.CertManagerSpec{
		Enabled: true, IssuerRef: natsv1alpha1.IssuerReference{Name: "ca"}}}
	var names []string
	spec := Certificate(c).Object["spec"].(map[string]any)
	for _, n := range spec["dnsNames"].([]any) {
		names = append(names, n.(string))
	}
	cert := &x509.Certificate{DNSNames: names}
	hosts := regexp.MustCompile(`tls://([^:]+):6222`).FindAllStringSubmatch(RenderConfig(c).Text, -1)
	if len(hosts) != 3 {
		t.Fatalf("routes %v", hosts)
	}
	for _, h := range hosts {
		if err := cert.VerifyHostname(h[1]); err != nil {
			t.Errorf("route host %s: %v", h[1], err)
		}
	}
}
