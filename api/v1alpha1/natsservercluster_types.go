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

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// DefaultVersion is the NATS server version a CR gets when spec.version is not set.
const DefaultVersion = "2.15.4"

// StorageType is where JetStream keeps stream data on the servers.
// +kubebuilder:validation:Enum=file;memory
type StorageType string

const (
	StorageFile   StorageType = "file"
	StorageMemory StorageType = "memory"
)

// RetentionPolicy maps to the StatefulSet persistentVolumeClaimRetentionPolicy values.
// +kubebuilder:validation:Enum=Retain;Delete
type RetentionPolicy string

const (
	RetentionRetain RetentionPolicy = "Retain"
	RetentionDelete RetentionPolicy = "Delete"
)

// SecretReference names a Secret in the namespace of the CR. It has no namespace field.
type SecretReference struct {
	// name of the Secret in the namespace of the CR.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`
}

// SecretRefHolder carries one Secret reference.
type SecretRefHolder struct {
	// secretRef names the Secret.
	// +required
	SecretRef SecretReference `json:"secretRef"`
}

// NatsServerClusterSpec defines the desired state of NatsServerCluster.
// +kubebuilder:validation:XValidation:rule="self.jetstream.enabled == oldSelf.jetstream.enabled",message="spec.jetstream.enabled is fixed at creation"
// +kubebuilder:validation:XValidation:rule="!self.jetstream.enabled || self.jetstream.storage == oldSelf.jetstream.storage",message="spec.jetstream.storage is immutable while JetStream is enabled"
// +kubebuilder:validation:XValidation:rule="!self.jetstream.enabled || self.jetstream.fileStore.size == oldSelf.jetstream.fileStore.size",message="spec.jetstream.fileStore.size is immutable while JetStream is enabled"
// +kubebuilder:validation:XValidation:rule="!self.jetstream.enabled || (has(self.jetstream.fileStore.storageClassName) == has(oldSelf.jetstream.fileStore.storageClassName) && (!has(self.jetstream.fileStore.storageClassName) || self.jetstream.fileStore.storageClassName == oldSelf.jetstream.fileStore.storageClassName))",message="spec.jetstream.fileStore.storageClassName is immutable while JetStream is enabled"
// +kubebuilder:validation:XValidation:rule="!self.jetstream.enabled || ((self.replicas == 1) == (oldSelf.replicas == 1))",message="spec.replicas cannot change between 1 and a larger value while JetStream is enabled"
type NatsServerClusterSpec struct {
	// replicas is the number of NATS servers: 1, 3 or 5.
	// +kubebuilder:validation:Enum=1;3;5
	// +kubebuilder:default=1
	// +optional
	Replicas int32 `json:"replicas,omitempty"`

	// version is the NATS server version, a patch release of one of the two supported minor versions.
	// +kubebuilder:validation:Pattern=`^2\.(14|15)\.(0|[1-9][0-9]*)$`
	// +kubebuilder:default="2.15.4"
	// +optional
	Version string `json:"version,omitempty"`

	// image overrides the container image reference; spec.version is still checked.
	// +optional
	Image string `json:"image,omitempty"`

	// jetstream configures JetStream on the servers.
	// +kubebuilder:default={}
	// +optional
	JetStream JetStreamSpec `json:"jetstream,omitzero"`

	// service configures the client Service.
	// +kubebuilder:default={}
	// +optional
	Service ServiceSpec `json:"service,omitzero"`

	// advertise configures the client URLs the servers advertise.
	// +kubebuilder:default={}
	// +optional
	Advertise AdvertiseSpec `json:"advertise,omitzero"`

	// lameDuck configures the graceful shutdown of a server.
	// +kubebuilder:default={}
	// +optional
	LameDuck LameDuckSpec `json:"lameDuck,omitzero"`

	// rollout configures how changes are rolled out to the servers.
	// +kubebuilder:default={}
	// +optional
	Rollout RolloutSpec `json:"rollout,omitzero"`

	// listeners enables optional client listeners.
	// +optional
	Listeners ListenersSpec `json:"listeners,omitzero"`

	// tls references the Secrets with certificates for the client listener and the routes.
	// +optional
	TLS *TLSSpec `json:"tls,omitempty"`

	// auth references the Secret whose key auth.conf holds the NATS authorization fragment.
	// Without it the servers accept clients without authentication.
	// +optional
	Auth *SecretRefHolder `json:"auth,omitempty"`

	// systemAccount references the Secret with the credentials of a user of the $SYS account,
	// used only to remove servers from the JetStream meta group on scale-down.
	// +optional
	SystemAccount *SecretRefHolder `json:"systemAccount,omitempty"`

	// scaleDown acknowledges a reduction of spec.replicas.
	// +optional
	ScaleDown *ScaleDownSpec `json:"scaleDown,omitempty"`

	// resources of the nats container. Each request and limit set here overrides the same value of
	// natsDefaults.resources in the operator chart; the others come from there. With a memory limit
	// the operator sets GOMEMLIMIT to 80 % of it.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// nodeSelector of the server pods.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// tolerations of the server pods.
	// +listType=atomic
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// affinity of the server pods. The operator spreads the servers over the nodes in addition to it.
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`

	// imagePullSecrets of the server pods, Secrets in the namespace of the CR.
	// +listType=atomic
	// +optional
	ImagePullSecrets []SecretReference `json:"imagePullSecrets,omitempty"`

	// podSecurityContext of the server pods.
	// +optional
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`

	// securityContext of both containers of the server pods.
	// +optional
	SecurityContext *corev1.SecurityContext `json:"securityContext,omitempty"`
}

// JetStreamSpec configures JetStream.
type JetStreamSpec struct {
	// enabled turns JetStream on; it is fixed at creation.
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled"`

	// storage is where JetStream keeps stream data on the servers.
	// +kubebuilder:default=file
	// +optional
	Storage StorageType `json:"storage,omitempty"`

	// fileStore configures the per-server PVC for file storage.
	// +kubebuilder:default={}
	// +optional
	FileStore FileStoreSpec `json:"fileStore,omitzero"`

	// memoryStore configures memory storage.
	// +kubebuilder:default={}
	// +optional
	MemoryStore MemoryStoreSpec `json:"memoryStore,omitzero"`
}

// FileStoreSpec configures the JetStream PVC of each server.
type FileStoreSpec struct {
	// size of the PVC of each server; also the max_file_store of the server.
	// +kubebuilder:default="10Gi"
	// +optional
	Size resource.Quantity `json:"size,omitzero"`

	// storageClassName of the PVCs; the cluster default when empty.
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// retention maps to the StatefulSet PVC retention policy.
	// +kubebuilder:default={}
	// +optional
	Retention RetentionSpec `json:"retention,omitzero"`

	// adoptExisting lets the operator use PVCs left by another cluster with the same name.
	// +optional
	AdoptExisting bool `json:"adoptExisting,omitempty"`
}

// RetentionSpec is the PVC retention policy.
type RetentionSpec struct {
	// whenDeleted applies when the CR is deleted.
	// +kubebuilder:default=Retain
	// +optional
	WhenDeleted RetentionPolicy `json:"whenDeleted,omitempty"`

	// whenScaled applies to the PVCs of removed servers on scale-down.
	// +kubebuilder:default=Retain
	// +optional
	WhenScaled RetentionPolicy `json:"whenScaled,omitempty"`
}

// MemoryStoreSpec configures JetStream memory storage.
type MemoryStoreSpec struct {
	// size is the max_memory_store of each server.
	// +kubebuilder:default="1Gi"
	// +optional
	Size resource.Quantity `json:"size,omitzero"`
}

// ServiceSpec configures the client Service.
type ServiceSpec struct {
	// type of the client Service.
	// +kubebuilder:validation:Enum=ClusterIP;NodePort;LoadBalancer
	// +kubebuilder:default=ClusterIP
	// +optional
	Type string `json:"type,omitempty"`
}

// AdvertiseSpec configures the client URLs the servers advertise.
type AdvertiseSpec struct {
	// clientURLs lets servers send their pod addresses to clients as reconnect URLs.
	// +kubebuilder:default=false
	// +optional
	ClientURLs bool `json:"clientURLs"`

	// clientAdvertise sets client_advertise on every server.
	// +optional
	ClientAdvertise string `json:"clientAdvertise,omitempty"`
}

// LameDuckSpec configures the lame duck mode on shutdown.
type LameDuckSpec struct {
	// gracePeriod before clients are evicted.
	// +kubebuilder:default="10s"
	// +optional
	GracePeriod metav1.Duration `json:"gracePeriod,omitzero"`

	// duration over which clients are evicted.
	// +kubebuilder:default="30s"
	// +optional
	Duration metav1.Duration `json:"duration,omitzero"`
}

// RolloutSpec configures rollouts.
type RolloutSpec struct {
	// stepTimeout is how long a replaced server may take to become ready and healthy.
	// +kubebuilder:default="10m"
	// +optional
	StepTimeout metav1.Duration `json:"stepTimeout,omitzero"`

	// force skips the rollout precondition when reverting spec.version or spec.image.
	// +optional
	Force bool `json:"force,omitempty"`

	// allowDowngrade allows a minor version downgrade. After it, streams and consumers that
	// require a higher JetStream API level than the older server supports, or whose
	// configuration has fields the older server does not know, are reported as unsupported
	// and go offline until the version is raised again; their data is not deleted.
	// +optional
	AllowDowngrade bool `json:"allowDowngrade,omitempty"`
}

// ListenersSpec enables optional client listeners.
type ListenersSpec struct {
	// websocket enables the websocket listener on port 8080.
	// +optional
	Websocket ListenerSpec `json:"websocket,omitzero"`

	// leafnodes enables the leafnodes listener on port 7422.
	// +optional
	Leafnodes ListenerSpec `json:"leafnodes,omitzero"`
}

// ListenerSpec enables one listener.
type ListenerSpec struct {
	// enabled turns the listener on.
	// +optional
	Enabled bool `json:"enabled,omitempty"`
}

// IssuerReference names a cert-manager issuer.
type IssuerReference struct {
	// name of the Issuer or ClusterIssuer.
	// +kubebuilder:validation:MinLength=1
	// +required
	Name string `json:"name"`

	// kind of the issuer.
	// +kubebuilder:validation:Enum=Issuer;ClusterIssuer
	// +kubebuilder:default=Issuer
	// +optional
	Kind string `json:"kind,omitempty"`

	// group of the issuer.
	// +kubebuilder:default="cert-manager.io"
	// +optional
	Group string `json:"group,omitempty"`
}

// CertManagerSpec requests the server certificate from cert-manager (SECURITY-012).
type CertManagerSpec struct {
	// enabled makes the operator create a Certificate X-tls and use the Secret X-tls.
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled"`

	// issuerRef is the cert-manager issuer that signs the certificate.
	// +required
	IssuerRef IssuerReference `json:"issuerRef"`
}

// TLSSpec references the TLS Secrets. Certificate Secrets hold tls.crt and tls.key; the CA Secret holds ca.crt.
// +kubebuilder:validation:XValidation:rule="!has(self.certManager) || !self.certManager.enabled || (!has(self.client) && !has(self.routes))",message="spec.tls.certManager.enabled excludes spec.tls.client and spec.tls.routes"
type TLSSpec struct {
	// certManager requests the certificate of clients and routes from cert-manager instead of client and routes.
	// +optional
	CertManager *CertManagerSpec `json:"certManager,omitempty"`

	// client is the certificate of the client listener.
	// +optional
	Client *SecretRefHolder `json:"client,omitempty"`

	// routes is the certificate of the cluster routes.
	// +optional
	Routes *SecretRefHolder `json:"routes,omitempty"`

	// ca is the certificate authority for client and route verification.
	// +optional
	CA *SecretRefHolder `json:"ca,omitempty"`
}

// ScaleDownSpec acknowledges a reduction of spec.replicas.
type ScaleDownSpec struct {
	// acknowledge must equal the new spec.replicas for a scale-down to start.
	// +kubebuilder:validation:Enum=1;3;5
	// +optional
	Acknowledge *int32 `json:"acknowledge,omitempty"`
}

// NatsServerClusterStatus defines the observed state of NatsServerCluster.
type NatsServerClusterStatus struct {
	// observedGeneration is the generation the operator evaluated.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// conditions: Reconciled, PodsReady, ClientServiceAvailable, RolloutComplete,
	// JetStreamAvailable, Degraded and Ready.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// endpoints are the addresses applications connect to.
	// +optional
	Endpoints *EndpointsStatus `json:"endpoints,omitempty"`

	// version is the NATS version all servers report; empty while they differ.
	// +optional
	Version string `json:"version,omitempty"`

	// versions maps server name to reported version while the servers differ.
	// +optional
	Versions map[string]string `json:"versions,omitempty"`

	// secrets records the resourceVersion of every referenced Secret the operator applied.
	// +listType=map
	// +listMapKey=name
	// +optional
	Secrets []SecretStatus `json:"secrets,omitempty"`
}

// EndpointsStatus holds the client URL.
type EndpointsStatus struct {
	// client is nats://<name>.<namespace>.svc:4222, or tls:// with client TLS.
	// +optional
	Client string `json:"client,omitempty"`
}

// SecretStatus records an observed Secret.
type SecretStatus struct {
	// name of the Secret.
	Name string `json:"name"`

	// observedResourceVersion is the resourceVersion the operator last observed.
	// +optional
	ObservedResourceVersion string `json:"observedResourceVersion,omitempty"`

	// appliedResourceVersion is the observed version once its effect was verified on every server.
	// +optional
	AppliedResourceVersion string `json:"appliedResourceVersion,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=nsc
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=".spec.replicas"
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=".status.version"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 52",message="metadata.name must have at most 52 characters"
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="metadata.name must be a DNS label that starts with a letter"

// NatsServerCluster is the Schema for the natsserverclusters API
type NatsServerCluster struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of NatsServerCluster
	// +required
	Spec NatsServerClusterSpec `json:"spec"`

	// status defines the observed state of NatsServerCluster
	// +optional
	Status NatsServerClusterStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// NatsServerClusterList contains a list of NatsServerCluster
type NatsServerClusterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []NatsServerCluster `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &NatsServerCluster{}, &NatsServerClusterList{})
		return nil
	})
}
