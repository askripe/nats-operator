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
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

// Probe is one probe setting from the operator chart values natsDefaults.probes.
type Probe struct {
	Path             string
	PeriodSeconds    int32
	FailureThreshold int32
}

// Probes are the three probes of the NATS container (READINESS-010).
type Probes struct {
	Startup   Probe
	Readiness Probe
	Liveness  Probe
}

// DefaultProbes are the defaults of READINESS-010.
func DefaultProbes() Probes {
	return Probes{
		Startup:   Probe{Path: "/healthz", PeriodSeconds: 10, FailureThreshold: 90},
		Readiness: Probe{Path: "/healthz?js-server-only=true", PeriodSeconds: 10, FailureThreshold: 3},
		Liveness:  Probe{Path: "/healthz?js-server-only=true", PeriodSeconds: 30, FailureThreshold: 3},
	}
}

// Options are the operator-wide settings that are not in the CR.
type Options struct {
	Probes        Probes
	NatsImageRepo string
	ReloaderImage string
	// NatsResources are the defaults of the nats container; spec.resources overrides them value by
	// value (LIFECYCLE-019).
	NatsResources corev1.ResourceRequirements
	// ReloaderResources are the resources of every reloader container.
	ReloaderResources corev1.ResourceRequirements
	// PVCRetentionUnsupported is set when the API server drops persistentVolumeClaimRetentionPolicy
	// (Kubernetes before 1.27, LIFECYCLE-013).
	PVCRetentionUnsupported bool
	// ServerVersion is the API server version, for messages.
	ServerVersion string
}

// DefaultOptions follow the official chart nats 2.15.3.
func DefaultOptions() Options {
	reloader := corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse("50m"),
		corev1.ResourceMemory: resource.MustParse("32Mi"),
	}
	return Options{
		Probes:        DefaultProbes(),
		NatsImageRepo: "nats",
		ReloaderImage: "natsio/nats-server-config-reloader:0.25.0",
		ReloaderResources: corev1.ResourceRequirements{
			Requests: reloader,
			Limits:   reloader.DeepCopy(),
		},
	}
}

func meta(cr *natsv1alpha1.NatsServerCluster, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: cr.Namespace, Labels: Labels(cr)}
}

// ConfigMap holds nats.conf.
func ConfigMap(cr *natsv1alpha1.NatsServerCluster, cfg Config) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: meta(cr, ConfigMapName(cr)),
		Data:       map[string]string{ConfigFile: cfg.Text},
	}
}

func tcpProtocol(tls bool) *string {
	if tls {
		return ptr.To("tls")
	}
	return ptr.To("tcp")
}

func clientTLS(cr *natsv1alpha1.NatsServerCluster) bool {
	return EffectiveTLS(cr).Client != ""
}

// Certificate is the cert-manager Certificate of SECURITY-012, or nil when certManager is not enabled.
func Certificate(cr *natsv1alpha1.NatsServerCluster) *unstructured.Unstructured {
	if !CertManagerEnabled(cr) {
		return nil
	}
	ref := cr.Spec.TLS.CertManager.IssuerRef
	kind, group := ref.Kind, ref.Group
	if kind == "" {
		kind = "Issuer"
	}
	if group == "" {
		group = "cert-manager.io"
	}
	ns := cr.Namespace
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1",
		"kind":       "Certificate",
		"metadata": map[string]any{
			"name":      CertificateName(cr),
			"namespace": ns,
		},
		"spec": map[string]any{
			"secretName": CertificateName(cr),
			"issuerRef":  map[string]any{"name": ref.Name, "kind": kind, "group": group},
			"dnsNames": []any{
				cr.Name,
				cr.Name + "." + ns,
				cr.Name + "." + ns + ".svc",
				"*." + HeadlessServiceName(cr),
				"*." + HeadlessServiceName(cr) + "." + ns + ".svc",
			},
		},
	}}
	labels := map[string]string{}
	for k, v := range Labels(cr) {
		labels[k] = v
	}
	u.SetLabels(labels)
	return u
}

// ClientService exposes the client port and the enabled optional listeners (NETWORKING-002).
func ClientService(cr *natsv1alpha1.NatsServerCluster) *corev1.Service {
	tls := clientTLS(cr)
	ports := []corev1.ServicePort{{
		Name: "nats", Port: PortClient, TargetPort: intstr.FromString("nats"), AppProtocol: tcpProtocol(tls),
	}}
	if cr.Spec.Listeners.Websocket.Enabled {
		app := "http"
		if tls {
			app = "https"
		}
		ports = append(ports, corev1.ServicePort{
			Name: "websocket", Port: PortWebsocket, TargetPort: intstr.FromString("websocket"), AppProtocol: ptr.To(app),
		})
	}
	if cr.Spec.Listeners.Leafnodes.Enabled {
		ports = append(ports, corev1.ServicePort{
			Name: "leafnodes", Port: PortLeafnodes, TargetPort: intstr.FromString("leafnodes"), AppProtocol: tcpProtocol(tls),
		})
	}
	return &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: meta(cr, ClientServiceName(cr)),
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceType(cr.Spec.Service.Type),
			Selector: SelectorLabels(cr),
			Ports:    ports,
		},
	}
}

// HeadlessService is the StatefulSet's serviceName (NETWORKING-003, NETWORKING-005).
func HeadlessService(cr *natsv1alpha1.NatsServerCluster) *corev1.Service {
	ports := []corev1.ServicePort{{
		Name: "nats", Port: PortClient, TargetPort: intstr.FromString("nats"), AppProtocol: tcpProtocol(clientTLS(cr)),
	}}
	if cr.Spec.Replicas > 1 {
		routeTLS := EffectiveTLS(cr).Routes != ""
		ports = append(ports, corev1.ServicePort{
			Name: "cluster", Port: PortCluster, TargetPort: intstr.FromString("cluster"), AppProtocol: tcpProtocol(routeTLS),
		})
	}
	ports = append(ports, corev1.ServicePort{
		Name: "monitor", Port: PortMonitor, TargetPort: intstr.FromString("monitor"), AppProtocol: ptr.To("http"),
	})
	return &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: meta(cr, HeadlessServiceName(cr)),
		Spec: corev1.ServiceSpec{
			ClusterIP:                corev1.ClusterIPNone,
			PublishNotReadyAddresses: true,
			Selector:                 SelectorLabels(cr),
			Ports:                    ports,
		},
	}
}

// PodDisruptionBudget allows one unavailable server; only for more than one server.
func PodDisruptionBudget(cr *natsv1alpha1.NatsServerCluster) *policyv1.PodDisruptionBudget {
	if cr.Spec.Replicas <= 1 {
		return nil
	}
	return &policyv1.PodDisruptionBudget{
		TypeMeta:   metav1.TypeMeta{APIVersion: "policy/v1", Kind: "PodDisruptionBudget"},
		ObjectMeta: meta(cr, PDBName(cr)),
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable: ptr.To(intstr.FromInt32(1)),
			Selector:       &metav1.LabelSelector{MatchLabels: SelectorLabels(cr)},
		},
	}
}

func httpProbe(p Probe) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{Path: p.Path, Port: intstr.FromString("monitor")},
		},
		InitialDelaySeconds: 10,
		TimeoutSeconds:      5,
		PeriodSeconds:       p.PeriodSeconds,
		SuccessThreshold:    1,
		FailureThreshold:    p.FailureThreshold,
	}
}

func secretVolume(name, secret string) corev1.Volume {
	return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: secret}}}
}

func retention(p natsv1alpha1.RetentionPolicy) appsv1.PersistentVolumeClaimRetentionPolicyType {
	if p == natsv1alpha1.RetentionDelete {
		return appsv1.DeletePersistentVolumeClaimRetentionPolicyType
	}
	return appsv1.RetainPersistentVolumeClaimRetentionPolicyType
}

func retentionDelete(cr *natsv1alpha1.NatsServerCluster) bool {
	r := cr.Spec.JetStream.FileStore.Retention
	return r.WhenDeleted == natsv1alpha1.RetentionDelete || r.WhenScaled == natsv1alpha1.RetentionDelete
}

// RetentionPolicy is the StatefulSet's persistentVolumeClaimRetentionPolicy (LIFECYCLE-013, DECISION-19).
// Retain for both is the Kubernetes behaviour without the field, so the field is set only when a Delete
// is asked for, and never on an API server that would drop it: a dropped field makes every apply a write.
func RetentionPolicy(cr *natsv1alpha1.NatsServerCluster, opts Options) *appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy {
	if !retentionDelete(cr) || opts.PVCRetentionUnsupported {
		return nil
	}
	r := cr.Spec.JetStream.FileStore.Retention
	return &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
		WhenDeleted: retention(r.WhenDeleted),
		WhenScaled:  retention(r.WhenScaled),
	}
}

// RetentionNotApplied reports a Delete retention that the API server cannot apply (LIFECYCLE-013).
func RetentionNotApplied(cr *natsv1alpha1.NatsServerCluster, opts Options) bool {
	return retentionDelete(cr) && opts.PVCRetentionUnsupported
}

// Image is the NATS container image of the CR.
func Image(cr *natsv1alpha1.NatsServerCluster, opts Options) string {
	if cr.Spec.Image != "" {
		return cr.Spec.Image
	}
	return opts.NatsImageRepo + ":" + cr.Spec.Version + "-alpine"
}

// Resources are the resources of the nats container: the defaults of the operator overridden by
// spec.resources value by value. When that puts a request above the limit of the same resource, the
// value that comes from the defaults follows the value of the CR (LIFECYCLE-019).
func Resources(cr *natsv1alpha1.NatsServerCluster, opts Options) corev1.ResourceRequirements {
	out := *opts.NatsResources.DeepCopy()
	own := cr.Spec.Resources
	if own == nil {
		return out
	}
	override := func(dst *corev1.ResourceList, src corev1.ResourceList) {
		if len(src) > 0 && *dst == nil {
			*dst = corev1.ResourceList{}
		}
		for name, q := range src {
			(*dst)[name] = q.DeepCopy()
		}
	}
	override(&out.Requests, own.Requests)
	override(&out.Limits, own.Limits)
	for name, request := range out.Requests {
		limit, ok := out.Limits[name]
		if !ok || request.Cmp(limit) <= 0 {
			continue
		}
		_, ownRequest := own.Requests[name]
		_, ownLimit := own.Limits[name]
		switch {
		case ownRequest && !ownLimit:
			out.Limits[name] = request.DeepCopy()
		case ownLimit && !ownRequest:
			out.Requests[name] = limit.DeepCopy()
		}
	}
	if len(own.Claims) > 0 {
		out.Claims = own.DeepCopy().Claims
	}
	return out
}

func natsEnv(resources corev1.ResourceRequirements) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
		{Name: "SERVER_NAME", Value: "$(POD_NAME)"},
	}
	if limit, ok := resources.Limits[corev1.ResourceMemory]; ok && !limit.IsZero() {
		env = append(env, corev1.EnvVar{Name: "GOMEMLIMIT", Value: strconv.FormatInt(limit.Value()/10*8+limit.Value()%10*8/10, 10)})
	}
	return env
}

// spread asks the scheduler to put the servers on different nodes and lets them start when it cannot.
func spread(cr *natsv1alpha1.NatsServerCluster) []corev1.TopologySpreadConstraint {
	if cr.Spec.Replicas <= 1 {
		return nil
	}
	return []corev1.TopologySpreadConstraint{{
		MaxSkew:           1,
		TopologyKey:       corev1.LabelHostname,
		WhenUnsatisfiable: corev1.ScheduleAnyway,
		LabelSelector:     &metav1.LabelSelector{MatchLabels: SelectorLabels(cr)},
	}}
}

func pullSecrets(cr *natsv1alpha1.NatsServerCluster) []corev1.LocalObjectReference {
	var out []corev1.LocalObjectReference
	for _, s := range cr.Spec.ImagePullSecrets {
		out = append(out, corev1.LocalObjectReference{Name: s.Name})
	}
	return out
}

// StatefulSet runs the servers. partition is the rollout partition chosen by the rollout gate.
func StatefulSet(cr *natsv1alpha1.NatsServerCluster, cfg Config, opts Options, partition int32) *appsv1.StatefulSet {
	s := cr.DeepCopy().Spec
	resources := Resources(cr, opts)
	fileStore := s.JetStream.Enabled && s.JetStream.Storage != natsv1alpha1.StorageMemory

	volumes := []corev1.Volume{
		{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: ConfigMapName(cr)}}}},
		{Name: "pid", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
	}
	mounts := []corev1.VolumeMount{
		{Name: "config", MountPath: DirConfig},
		{Name: "pid", MountPath: DirPID},
	}
	reloaderArgs := []string{"-pid", PIDFile, "-config", DirConfig + "/" + ConfigFile}
	addSecret := func(volName, secret, dir string, files ...string) {
		volumes = append(volumes, secretVolume(volName, secret))
		mounts = append(mounts, corev1.VolumeMount{Name: volName, MountPath: dir})
		for _, f := range files {
			reloaderArgs = append(reloaderArgs, "-config", dir+"/"+f)
		}
	}
	if n := cfg.Mounts.Client; n != "" {
		addSecret(VolumeTLSClient, n, DirTLSClient, "tls.crt", "tls.key")
	}
	if n := cfg.Mounts.Routes; n != "" {
		addSecret(VolumeTLSRoutes, n, DirTLSRoutes, "tls.crt", "tls.key")
	}
	if n := cfg.Mounts.CA; n != "" {
		addSecret(VolumeTLSCA, n, DirTLSCA, "ca.crt")
	}
	if n := cfg.Mounts.Auth; n != "" {
		addSecret(VolumeAuth, n, DirAuth, "auth.conf")
	}

	natsMounts := append([]corev1.VolumeMount{}, mounts...)
	var claims []corev1.PersistentVolumeClaim
	if fileStore {
		natsMounts = append(natsMounts, corev1.VolumeMount{Name: ClaimTemplateName, MountPath: DirData})
		claimLabels := Labels(cr)
		claimLabels[LabelClusterUID] = string(cr.UID)
		claims = []corev1.PersistentVolumeClaim{{
			ObjectMeta: metav1.ObjectMeta{Name: ClaimTemplateName, Labels: claimLabels},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				StorageClassName: s.JetStream.FileStore.StorageClassName,
				Resources: corev1.VolumeResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceStorage: s.JetStream.FileStore.Size},
				},
			},
		}}
	}

	ports := []corev1.ContainerPort{{Name: "nats", ContainerPort: PortClient}}
	if s.Replicas > 1 {
		ports = append(ports, corev1.ContainerPort{Name: "cluster", ContainerPort: PortCluster})
	}
	if s.Listeners.Websocket.Enabled {
		ports = append(ports, corev1.ContainerPort{Name: "websocket", ContainerPort: PortWebsocket})
	}
	if s.Listeners.Leafnodes.Enabled {
		ports = append(ports, corev1.ContainerPort{Name: "leafnodes", ContainerPort: PortLeafnodes})
	}
	ports = append(ports, corev1.ContainerPort{Name: "monitor", ContainerPort: PortMonitor})

	grace := int64(s.LameDuck.GracePeriod.Seconds() + s.LameDuck.Duration.Seconds() + 20)

	sts := &appsv1.StatefulSet{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
		ObjectMeta: meta(cr, StatefulSetName(cr)),
		Spec: appsv1.StatefulSetSpec{
			Replicas:            ptr.To(s.Replicas),
			ServiceName:         HeadlessServiceName(cr),
			PodManagementPolicy: appsv1.ParallelPodManagement,
			Selector:            &metav1.LabelSelector{MatchLabels: SelectorLabels(cr)},
			UpdateStrategy: appsv1.StatefulSetUpdateStrategy{
				Type: appsv1.RollingUpdateStatefulSetStrategyType,
				RollingUpdate: &appsv1.RollingUpdateStatefulSetStrategy{
					Partition: ptr.To(partition),
				},
			},
			PersistentVolumeClaimRetentionPolicy: RetentionPolicy(cr, opts),
			VolumeClaimTemplates:                 claims,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      Labels(cr),
					Annotations: map[string]string{AnnotationRestartHash: RestartHash(cfg)},
				},
				Spec: corev1.PodSpec{
					ShareProcessNamespace:         ptr.To(true),
					TerminationGracePeriodSeconds: ptr.To(grace),
					Volumes:                       volumes,
					NodeSelector:                  s.NodeSelector,
					Tolerations:                   s.Tolerations,
					Affinity:                      s.Affinity,
					TopologySpreadConstraints:     spread(cr),
					ImagePullSecrets:              pullSecrets(cr),
					SecurityContext:               s.PodSecurityContext,
					Containers: []corev1.Container{
						{
							Name:            "nats",
							Image:           Image(cr, opts),
							Args:            []string{"--config", DirConfig + "/" + ConfigFile},
							Env:             natsEnv(resources),
							Resources:       resources,
							SecurityContext: s.SecurityContext,
							Ports:           ports,
							VolumeMounts:    natsMounts,
							StartupProbe:    httpProbe(opts.Probes.Startup),
							ReadinessProbe:  httpProbe(opts.Probes.Readiness),
							LivenessProbe:   httpProbe(opts.Probes.Liveness),
							Lifecycle: &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{
								Exec: &corev1.ExecAction{Command: []string{"nats-server", "-sl=ldm=" + PIDFile}},
							}},
						},
						{
							Name:            "reloader",
							Image:           opts.ReloaderImage,
							Args:            reloaderArgs,
							Resources:       *opts.ReloaderResources.DeepCopy(),
							SecurityContext: s.SecurityContext.DeepCopy(),
							VolumeMounts:    mounts,
						},
					},
				},
			},
		},
	}
	return sts
}
