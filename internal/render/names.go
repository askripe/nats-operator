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

// Package render builds the Kubernetes objects of one NatsServerCluster.
package render

import (
	"fmt"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

const (
	LabelName       = "app.kubernetes.io/name"
	LabelInstance   = "app.kubernetes.io/instance"
	LabelManagedBy  = "app.kubernetes.io/managed-by"
	LabelClusterUID = "nats.askripe.github.io/cluster-uid"

	ManagedByValue = "nats-operator"
	NameValue      = "nats"

	ClaimTemplateName = "js"

	AnnotationRestartHash = "nats.askripe.github.io/restart-hash"

	PortClient    = 4222
	PortCluster   = 6222
	PortMonitor   = 8222
	PortWebsocket = 8080
	PortLeafnodes = 7422

	DirConfig    = "/etc/nats-config"
	DirPID       = "/var/run/nats"
	DirData      = "/data"
	DirTLSClient = "/etc/nats-certs/nats"
	DirTLSRoutes = "/etc/nats-certs/cluster"
	DirTLSCA     = "/etc/nats-ca-cert"
	DirAuth      = "/etc/nats-auth"

	// Names of the volumes with the files of a referenced Secret.
	VolumeTLSClient = "tls-client"
	VolumeTLSRoutes = "tls-routes"
	VolumeTLSCA     = "tls-ca"
	VolumeAuth      = "auth"

	ConfigFile = "nats.conf"
	PIDFile    = DirPID + "/nats.pid"
)

// StatefulSetName is the name of the StatefulSet, the client Service and the PodDisruptionBudget.
func StatefulSetName(cr *natsv1alpha1.NatsServerCluster) string { return cr.Name }

// ClientServiceName is the name of the client Service.
func ClientServiceName(cr *natsv1alpha1.NatsServerCluster) string { return cr.Name }

// HeadlessServiceName is the name of the headless Service.
func HeadlessServiceName(cr *natsv1alpha1.NatsServerCluster) string { return cr.Name + "-headless" }

// ConfigMapName is the name of the ConfigMap with nats.conf.
func ConfigMapName(cr *natsv1alpha1.NatsServerCluster) string { return cr.Name + "-config" }

// PDBName is the name of the PodDisruptionBudget.
func PDBName(cr *natsv1alpha1.NatsServerCluster) string { return cr.Name }

// PodName is the name of the server pod with the given ordinal.
func PodName(cr *natsv1alpha1.NatsServerCluster, ordinal int) string {
	return fmt.Sprintf("%s-%d", cr.Name, ordinal)
}

// PVCName is the name of the JetStream PVC of the given ordinal.
func PVCName(cr *natsv1alpha1.NatsServerCluster, ordinal int) string {
	return fmt.Sprintf("%s-%s-%d", ClaimTemplateName, cr.Name, ordinal)
}

// SelectorLabels select the server pods of the CR.
func SelectorLabels(cr *natsv1alpha1.NatsServerCluster) map[string]string {
	return map[string]string{
		LabelName:     NameValue,
		LabelInstance: cr.Name,
	}
}

// Labels are put on every managed object.
func Labels(cr *natsv1alpha1.NatsServerCluster) map[string]string {
	l := SelectorLabels(cr)
	l[LabelManagedBy] = ManagedByValue
	return l
}

// CertificateName is the name of the cert-manager Certificate and of the Secret it issues (SECURITY-012).
func CertificateName(cr *natsv1alpha1.NatsServerCluster) string { return cr.Name + "-tls" }

// CertManagerEnabled reports whether spec.tls.certManager.enabled is set.
func CertManagerEnabled(cr *natsv1alpha1.NatsServerCluster) bool {
	return cr.Spec.TLS != nil && cr.Spec.TLS.CertManager != nil && cr.Spec.TLS.CertManager.Enabled
}

// TLSSecrets names the Secrets that carry the TLS material of the servers; "" means none.
type TLSSecrets struct {
	Client string
	Routes string
	CA     string
}

// EffectiveTLS resolves spec.tls into Secret names: the user's Secrets (SECURITY-002), or the
// Secret issued by cert-manager for clients, routes and the CA (SECURITY-012). Routes need more
// than one server.
func EffectiveTLS(cr *natsv1alpha1.NatsServerCluster) TLSSecrets {
	t := cr.Spec.TLS
	if t == nil {
		return TLSSecrets{}
	}
	var out TLSSecrets
	if CertManagerEnabled(cr) {
		n := CertificateName(cr)
		out = TLSSecrets{Client: n, Routes: n, CA: n}
	} else {
		if t.Client != nil {
			out.Client = t.Client.SecretRef.Name
		}
		if t.Routes != nil {
			out.Routes = t.Routes.SecretRef.Name
		}
		if t.CA != nil {
			out.CA = t.CA.SecretRef.Name
		}
	}
	if cr.Spec.Replicas <= 1 {
		out.Routes = ""
	}
	return out
}

// Refs names the Secrets whose files the server pods mount; "" means none.
type Refs struct {
	Client string
	Routes string
	CA     string
	Auth   string
}

// RefsOf are the Secrets the spec asks for.
func RefsOf(cr *natsv1alpha1.NatsServerCluster) Refs {
	eff := EffectiveTLS(cr)
	out := Refs{Client: eff.Client, Routes: eff.Routes, CA: eff.CA}
	if cr.Spec.Auth != nil {
		out.Auth = cr.Spec.Auth.SecretRef.Name
	}
	return out
}
