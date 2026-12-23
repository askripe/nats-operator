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
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

const (
	// FieldManager is the server-side apply field manager of the operator.
	FieldManager = "nats-operator"
	// Resync is the periodic reconcile that refreshes health conditions (RECONCILIATION-009).
	Resync = 30 * time.Second
	// StampRefresh bounds how often only the health read time is rewritten in the status.
	StampRefresh = 60 * time.Second
	// MaxRetryDelay bounds the growing delay between retries of a failed reconcile (RECONCILIATION-005).
	MaxRetryDelay = 30 * time.Second
	// DefaultMaxConcurrentReconciles is how many CRs are reconciled at the same time (READINESS-013).
	DefaultMaxConcurrentReconciles = 4

	secretIndex = "spec.secretNames"
)

// NatsServerClusterReconciler reconciles a NatsServerCluster object
type NatsServerClusterReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
	Health   health.Source
	Remover  health.PeerRemover
	Options  render.Options
	Now      func() time.Time
	// HostOf overrides the address of a server's pod when set; tests have no kubelet and no pod IP.
	HostOf func(pod string) string
	// ResyncPeriod overrides Resync when set.
	ResyncPeriod time.Duration
	// MaxConcurrentReconciles is DefaultMaxConcurrentReconciles when not set.
	MaxConcurrentReconciles int
}

// +kubebuilder:rbac:groups=nats.askripe.github.io,resources=natsserverclusters,verbs=get;list;watch
// +kubebuilder:rbac:groups=nats.askripe.github.io,resources=natsserverclusters/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services;configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=cert-manager.io,resources=certificates,verbs=get;list;watch;create;update;patch;delete

// secretRef is one referenced Secret with everything its references need: the keys that must exist
// and the checks that show that the servers use it. One Secret may be named by several references.
type secretRef struct {
	name string
	keys []string
	// ports are the listeners that present tls.crt of the Secret.
	ports []int
	auth  bool
	ca    bool
}

func referencedSecrets(cr *natsv1alpha1.NatsServerCluster) []secretRef {
	var refs []secretRef
	ref := func(name string, keys ...string) *secretRef {
		i := slices.IndexFunc(refs, func(r secretRef) bool { return r.name == name })
		if i < 0 {
			refs = append(refs, secretRef{name: name})
			i = len(refs) - 1
		}
		for _, k := range keys {
			if !slices.Contains(refs[i].keys, k) {
				refs[i].keys = append(refs[i].keys, k)
			}
		}
		return &refs[i]
	}
	eff := render.EffectiveTLS(cr)
	if eff.Client != "" {
		r := ref(eff.Client, "tls.crt", "tls.key")
		r.ports = append(r.ports, render.PortClient)
	}
	if eff.Routes != "" {
		r := ref(eff.Routes, "tls.crt", "tls.key")
		r.ports = append(r.ports, render.PortCluster)
	}
	if eff.CA != "" {
		ref(eff.CA, "ca.crt").ca = true
	}
	if cr.Spec.Auth != nil {
		ref(cr.Spec.Auth.SecretRef.Name, "auth.conf").auth = true
	}
	return refs
}

func secretNames(cr *natsv1alpha1.NatsServerCluster) []string {
	set := map[string]bool{}
	for _, r := range referencedSecrets(cr) {
		set[r.name] = true
	}
	if cr.Spec.SystemAccount != nil {
		set[cr.Spec.SystemAccount.SecretRef.Name] = true
	}
	var out []string
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (r *NatsServerClusterReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *NatsServerClusterReconciler) event(cr *natsv1alpha1.NatsServerCluster, reason, msg string) {
	if r.Recorder != nil {
		r.Recorder.Eventf(cr, nil, corev1.EventTypeWarning, reason, reason, "%s", msg)
	}
}

// apply writes a managed object with server-side apply. It refuses an existing object that is
// not controlled by the CR (RECONCILIATION-006) and returns conflict=true in that case.
func (r *NatsServerClusterReconciler) apply(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, obj client.Object) (bool, error) {
	live := obj.DeepCopyObject().(client.Object)
	err := r.Get(ctx, types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}, live)
	if err == nil && !metav1.IsControlledBy(live, cr) {
		return true, nil
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	if err == nil {
		if err := r.repairServicePorts(ctx, live, obj); err != nil {
			return false, err
		}
	}
	if err := controllerutil.SetControllerReference(cr, obj, r.Scheme); err != nil {
		return false, err
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return false, err
	}
	u := &unstructured.Unstructured{Object: m}
	unstructured.RemoveNestedField(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(u.Object, "spec", "template", "metadata", "creationTimestamp")
	if tmpls, ok, _ := unstructured.NestedSlice(u.Object, "spec", "volumeClaimTemplates"); ok {
		for i := range tmpls {
			if t, ok := tmpls[i].(map[string]any); ok {
				unstructured.RemoveNestedField(t, "metadata", "creationTimestamp")
				unstructured.RemoveNestedField(t, "status")
				tmpls[i] = t
			}
		}
		_ = unstructured.SetNestedSlice(u.Object, tmpls, "spec", "volumeClaimTemplates")
	}
	return false, r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(FieldManager), client.ForceOwnership)
}

// repairServicePorts replaces the port list of a managed Service when another client changed a
// port number. Service ports are a list keyed by port and protocol, so server-side apply alone
// would add the desired port next to the changed one instead of restoring it (RECONCILIATION-004).
func (r *NatsServerClusterReconciler) repairServicePorts(ctx context.Context, live, desired client.Object) error {
	ls, ok1 := live.(*corev1.Service)
	ds, ok2 := desired.(*corev1.Service)
	if !ok1 || !ok2 {
		return nil
	}
	same := len(ls.Spec.Ports) == len(ds.Spec.Ports)
	for i := 0; same && i < len(ds.Spec.Ports); i++ {
		same = ls.Spec.Ports[i].Name == ds.Spec.Ports[i].Name && ls.Spec.Ports[i].Port == ds.Spec.Ports[i].Port
	}
	if same {
		return nil
	}
	patch := client.MergeFrom(ls.DeepCopy())
	ls.Spec.Ports = ds.Spec.Ports
	return r.Patch(ctx, ls, patch, client.FieldOwner(FieldManager))
}

// removeCertificate deletes the controlled Certificate X-tls when spec.tls.certManager is not
// enabled (SECURITY-012). Without the cert-manager CRD there is nothing to delete.
func (r *NatsServerClusterReconciler) removeCertificate(ctx context.Context, cr *natsv1alpha1.NatsServerCluster) error {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("cert-manager.io/v1")
	u.SetKind("Certificate")
	err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.CertificateName(cr)}, u)
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !metav1.IsControlledBy(u, cr) {
		return nil
	}
	uid := u.GetUID()
	if err := r.Delete(ctx, u, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return err
	}
	return nil
}

// removeUndesired deletes controlled PDBs that are no longer desired (RECONCILIATION-007).
func (r *NatsServerClusterReconciler) removeUndesired(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, pdbWanted bool) error {
	var list policyv1.PodDisruptionBudgetList
	if err := r.List(ctx, &list, client.InNamespace(cr.Namespace), client.MatchingLabels{render.LabelInstance: cr.Name}); err != nil {
		return err
	}
	for i := range list.Items {
		p := &list.Items[i]
		if !metav1.IsControlledBy(p, cr) || (pdbWanted && p.Name == render.PDBName(cr)) {
			continue
		}
		if err := r.Delete(ctx, p, client.Preconditions{UID: &p.UID}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return err
		}
	}
	return nil
}

// host returns the IP of the named pod, or "" when the pod does not exist or has no IP. Servers are
// read by pod IP, not by DNS name: DNS keeps the address of a recreated pod for the cache time.
func (r *NatsServerClusterReconciler) host(pods []corev1.Pod, name string) string {
	if r.HostOf != nil {
		return r.HostOf(name)
	}
	for i := range pods {
		if pods[i].Name == name && pods[i].Status.Phase != corev1.PodFailed && pods[i].Status.Phase != corev1.PodSucceeded {
			return pods[i].Status.PodIP
		}
	}
	return ""
}

const noPodIP = "the pod has no IP address"

// readServers reads every server concurrently (design: health client).
func (r *NatsServerClusterReconciler) readServers(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, pods []corev1.Pod) []ServerHealth {
	if r.Health == nil {
		return nil
	}
	out := make([]ServerHealth, cr.Spec.Replicas)
	var wg sync.WaitGroup
	for i := 0; i < int(cr.Spec.Replicas); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			pod := render.PodName(cr, i)
			host := r.host(pods, pod)
			if host == "" {
				none := health.Result{Error: noPodIP}
				out[i] = ServerHealth{Pod: pod, Full: none, Meta: none, VarzErr: noPodIP}
				return
			}
			s := ServerHealth{Pod: pod}
			s.Full = r.Health.Healthz(ctx, host, "")
			if cr.Spec.JetStream.Enabled {
				s.Meta = r.Health.Healthz(ctx, host, "js-meta-only=true")
			}
			if v, err := r.Health.Varz(ctx, host); err == nil {
				s.Varz = &v
			} else {
				s.VarzErr = err.Error()
			}
			out[i] = s
		}(i)
	}
	wg.Wait()
	return out
}

func certSerial(pemBytes []byte) string {
	b, _ := pem.Decode(pemBytes)
	if b == nil {
		return ""
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return ""
	}
	return c.SerialNumber.String()
}

func hashOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Reconcile renders, applies and evaluates one NatsServerCluster.
func (r *NatsServerClusterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	started := time.Now()
	cr := &natsv1alpha1.NatsServerCluster{}
	if err := r.Get(ctx, req.NamespacedName, cr); err != nil {
		if apierrors.IsNotFound(err) {
			forgetReconcile(req.NamespacedName)
			return ctrl.Result{}, nil
		}
		observeReconcile(req.NamespacedName, started, err)
		return ctrl.Result{}, err
	}
	if !cr.DeletionTimestamp.IsZero() {
		// Garbage collection is deleting the managed objects; writing one would create it again
		// (LIFECYCLE-012).
		return ctrl.Result{}, nil
	}
	res, err := r.reconcileCluster(ctx, cr)
	observeReconcile(req.NamespacedName, started, err)
	return res, err
}

func (r *NatsServerClusterReconciler) reconcileCluster(ctx context.Context, cr *natsv1alpha1.NatsServerCluster) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	now := r.now()
	opts := r.Options
	if opts.ReloaderImage == "" || opts.NatsImageRepo == "" || opts.Probes.Liveness.Path == "" {
		opts = render.DefaultOptions()
	}
	appliedMsg := "desired objects applied"
	if render.RetentionNotApplied(cr, opts) {
		appliedMsg += "; PVC retention Delete not applied: Kubernetes " + opts.ServerVersion + " does not support persistentVolumeClaimRetentionPolicy"
	}
	var found problems
	fail := found.add

	// Referenced Secrets (SECURITY-004, SECURITY-006).
	secrets := map[string]*corev1.Secret{}
	var missing []string
	for _, ref := range referencedSecrets(cr) {
		s := &corev1.Secret{}
		err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: ref.name}, s)
		if apierrors.IsNotFound(err) {
			missing = append(missing, ref.name)
			continue
		}
		if err != nil {
			return r.readFailed(ctx, cr, "Secret "+ref.name, err)
		}
		for _, k := range ref.keys {
			if _, ok := s.Data[k]; !ok {
				missing = append(missing, ref.name+"/"+k)
			}
		}
		secrets[ref.name] = s
	}
	if len(missing) > 0 {
		msg := "referenced Secret or key not found: " + strings.Join(missing, ", ")
		fail("SecretNotFound", msg)
		r.event(cr, "SecretNotFound", msg)
	}

	// Pods as the source of the server addresses; the rollout gate lists them again after the reads.
	var addressed corev1.PodList
	if err := r.List(ctx, &addressed, client.InNamespace(cr.Namespace), client.MatchingLabels(render.SelectorLabels(cr))); err != nil {
		return r.readFailed(ctx, cr, "pods of the cluster", err)
	}

	// Scale-down guard (LIFECYCLE-010). Until it passes, the cluster is rendered for the servers it
	// runs now; the copy keeps the UID and the status, and a status write ignores its spec.
	var servers []ServerHealth
	scaleDownBlocked := ""
	scaleDownFrom := int32(0)
	early := &appsv1.StatefulSet{}
	err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.StatefulSetName(cr)}, early)
	if client.IgnoreNotFound(err) != nil {
		return r.readFailed(ctx, cr, "StatefulSet "+render.StatefulSetName(cr), err)
	}
	if err == nil && metav1.IsControlledBy(early, cr) && cr.Spec.JetStream.Enabled && early.Spec.Replicas != nil && *early.Spec.Replicas > cr.Spec.Replicas {
		current := *early.Spec.Replicas
		eff := cr.DeepCopy()
		eff.Spec.Replicas = current
		account := ""
		if _, _, err := r.systemCredentials(ctx, cr); err != nil {
			if !errors.As(err, &systemAccountError{}) {
				return r.readFailed(ctx, cr, "Secret "+cr.Spec.SystemAccount.SecretRef.Name, err)
			}
			account = err.Error()
		}
		streams, unread := r.readStreams(ctx, cr, addressed.Items, current)
		// Read last: the shorter the time to the reduction, the less a replica can fall behind.
		servers = r.readServers(ctx, eff, addressed.Items)
		scaleDownBlocked = ScaleDownGuard(cr, current, servers, streams, unread, account)
		if scaleDownBlocked == "" {
			scaleDownFrom = current
			servers = servers[:min(len(servers), int(cr.Spec.Replicas))]
		} else {
			cr = eff
		}
	}
	if servers == nil {
		servers = r.readServers(ctx, cr, addressed.Items)
	}
	liveCM := &corev1.ConfigMap{}
	var liveAnnotations map[string]string
	err = r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.ConfigMapName(cr)}, liveCM)
	if client.IgnoreNotFound(err) != nil {
		return r.readFailed(ctx, cr, "ConfigMap "+render.ConfigMapName(cr), err)
	}
	if err == nil && metav1.IsControlledBy(liveCM, cr) {
		liveAnnotations = map[string]string{}
		for k, v := range liveCM.Annotations {
			liveAnnotations[k] = v
		}
	}

	applyOne := func(kind string, obj client.Object) bool {
		conflict, err := r.apply(ctx, cr, obj)
		switch {
		case conflict:
			msg := fmt.Sprintf("%s/%s exists and is not managed by this NatsServerCluster", kind, obj.GetName())
			fail("NameConflict", msg)
			r.event(cr, "NameConflict", msg)
		case err != nil:
			log.Error(err, "Could not apply object", "kind", kind, "name", obj.GetName())
			fail("ApplyFailed", fmt.Sprintf("applying %s %s failed: %v", kind, obj.GetName(), err))
		}
		return !conflict && err == nil
	}
	applyOne("Service", render.ClientService(cr))
	headless := applyOne("Service", render.HeadlessService(cr))
	if cert := render.Certificate(cr); cert != nil {
		applyOne("Certificate", cert)
	} else if err := r.removeCertificate(ctx, cr); err != nil {
		fail("ApplyFailed", "removing Certificate "+render.CertificateName(cr)+" failed: "+err.Error())
	}
	pdb := render.PodDisruptionBudget(cr)
	if pdb != nil {
		applyOne("PodDisruptionBudget", pdb)
	}
	if err := r.removeUndesired(ctx, cr, pdb != nil); err != nil {
		fail("ApplyFailed", "removing undesired objects failed: "+err.Error())
	}

	// StatefulSet: guards and rollout gate.
	liveSTS := &appsv1.StatefulSet{}
	err = r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.StatefulSetName(cr)}, liveSTS)
	if client.IgnoreNotFound(err) != nil {
		return r.readFailed(ctx, cr, "StatefulSet "+render.StatefulSetName(cr), err)
	}
	var stsPtr *appsv1.StatefulSet
	if err == nil {
		stsPtr = liveSTS
	}
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(cr.Namespace), client.MatchingLabels(render.SelectorLabels(cr))); err != nil {
		return r.readFailed(ctx, cr, "pods of the cluster", err)
	}

	rollout := RolloutState{}
	skipSTS := !headless || len(missing) > 0
	if stsPtr == nil && !skipSTS && cr.Spec.JetStream.Enabled && cr.Spec.JetStream.Storage != natsv1alpha1.StorageMemory &&
		!cr.Spec.JetStream.FileStore.AdoptExisting {
		var stale []string
		for i := 0; i < int(cr.Spec.Replicas); i++ {
			pvc := &corev1.PersistentVolumeClaim{}
			name := render.PVCName(cr, i)
			err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: name}, pvc)
			if client.IgnoreNotFound(err) != nil {
				return r.readFailed(ctx, cr, "PersistentVolumeClaim "+name, err)
			}
			if err == nil && pvc.Labels[render.LabelClusterUID] != string(cr.UID) {
				stale = append(stale, name)
			}
		}
		if len(stale) > 0 {
			msg := "PVCs of another cluster exist: " + strings.Join(stale, ", ")
			fail("StaleStorage", msg)
			r.event(cr, "StaleStorage", msg)
			skipSTS = true
		}
	}
	if stsPtr != nil && !metav1.IsControlledBy(stsPtr, cr) {
		msg := fmt.Sprintf("StatefulSet/%s exists and is not managed by this NatsServerCluster", stsPtr.Name)
		fail("NameConflict", msg)
		r.event(cr, "NameConflict", msg)
		skipSTS = true
		stsPtr = nil
	}

	// nats.conf and the pod template change in an order that keeps every server able to load the one
	// and to start with it (LIFECYCLE-016): the gate decides on the template first, then the ConfigMap
	// is written, then the StatefulSet.
	plan := planConfig(cr, liveAnnotations, stsPtr, pods.Items, servers)
	stage, cfg := plan.next, plan.next.Render(cr)
	cfg.Mounts = plan.mounts
	template := cfg
	hash := TemplateHash(render.StatefulSet(cr, template, opts, 0).Spec.Template)
	switch {
	case !skipSTS:
		rollout = Gate(cr, stsPtr, hash, pods.Items, servers, now)
	case stsPtr != nil && len(missing) > 0:
		rollout = heldBySecret(cr, stsPtr, servers, hash, missing)
	}
	if skipSTS || rollout.Annotations[AnnotationPending] == "true" {
		stage, cfg = plan.held, plan.held.Render(cr)
	}
	secretKey := func(name, key string) (string, bool) {
		s := secrets[name]
		if s == nil {
			return "", false
		}
		return string(s.Data[key]), true
	}
	refs := render.RefsOf(cr)
	auth := ""
	if stage.Files.Auth {
		auth, _ = secretKey(refs.Auth, "auth.conf")
	}
	cm := render.ConfigMap(cr, cfg)
	cm.Annotations = configAnnotations(liveAnnotations, hashOf(cfg.Text, auth), liveCM.Data[render.ConfigFile] != cfg.Text, servers, cr.Spec.Replicas)
	caPending := false
	if stage.Files.CA && refs.CA != "" {
		ca, known := secretKey(refs.CA, "ca.crt")
		caPending = caAnnotations(cm.Annotations, liveAnnotations, hashOf(ca), known, servers, cr.Spec.Replicas)
	}
	stageJSON, _ := json.Marshal(stage)
	cm.Annotations[annConfigStage] = string(stageJSON)
	if msg := stageMessage(cr, stage); msg != "" {
		fail("ConfigurationPending", msg)
	}
	if !applyOne("ConfigMap", cm) {
		// Servers must not be restarted into a configuration that was not written.
		skipSTS = true
	}

	if !skipSTS {
		from := scaleDownFrom
		if stsPtr != nil && from == 0 {
			if v, err := strconv.Atoi(stsPtr.Annotations[AnnotationScaledFrom]); err == nil {
				from = int32(v)
			}
		}
		if cr.Spec.JetStream.Enabled && scaleDownBlocked == "" && from > cr.Spec.Replicas {
			var live map[string]string
			if stsPtr != nil {
				live = stsPtr.Annotations
			}
			pr := r.removePeers(ctx, cr, from, live, pods.Items, now)
			if !pr.Done {
				for k, v := range pr.Annotations {
					rollout.Annotations[k] = v
				}
				rollout.Reason, rollout.Message = "PeerRemovalPending", pr.Message
			}
		}
		desired := render.StatefulSet(cr, template, opts, rollout.Partition)
		desired.Annotations = rollout.Annotations
		applyOne("StatefulSet", desired)
	}
	if scaleDownBlocked != "" {
		rollout.Reason, rollout.Message = "ScaleDownBlocked", scaleDownBlocked
	}

	// Observation and conditions.
	o := Observed{Servers: servers, ReadAt: now, SecretMissing: missing, Rollout: rollout}
	if err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.StatefulSetName(cr)}, liveSTS); err == nil &&
		metav1.IsControlledBy(liveSTS, cr) {
		o.StatefulSet = liveSTS
	}
	svc := &corev1.Service{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.ClientServiceName(cr)}, svc); err == nil &&
		metav1.IsControlledBy(svc, cr) {
		o.ClientService = true
		var slices discoveryv1.EndpointSliceList
		if err := r.List(ctx, &slices, client.InNamespace(cr.Namespace),
			client.MatchingLabels{discoveryv1.LabelServiceName: svc.Name}); err == nil {
			o.EndpointSlices = slices.Items
		}
	}
	if cr.Spec.JetStream.Enabled && cr.Spec.JetStream.Storage != natsv1alpha1.StorageMemory {
		for i := 0; i < int(cr.Spec.Replicas); i++ {
			pvc := &corev1.PersistentVolumeClaim{}
			if err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: render.PVCName(cr, i)}, pvc); err == nil &&
				pvc.Status.Phase == corev1.ClaimPending {
				o.PendingPVCs = append(o.PendingPVCs, pvc.Name)
			}
		}
	}

	// Secret versions (SECURITY-006, SECURITY-007).
	prev := map[string]natsv1alpha1.SecretStatus{}
	for _, s := range cr.Status.Secrets {
		prev[s.Name] = s
	}
	var secretStatus []natsv1alpha1.SecretStatus
	rotationPending := []string{}
	configPending := cm.Annotations[annConfigPend] == "true"
	for _, ref := range referencedSecrets(cr) {
		s := secrets[ref.name]
		if s == nil {
			continue
		}
		st := natsv1alpha1.SecretStatus{Name: ref.name, ObservedResourceVersion: s.ResourceVersion,
			AppliedResourceVersion: prev[ref.name].AppliedResourceVersion}
		if st.AppliedResourceVersion != st.ObservedResourceVersion {
			applied := true
			if len(ref.ports) > 0 {
				serial := certSerial(s.Data["tls.crt"])
				if serial == "" && len(s.Data["tls.crt"]) > 0 {
					fail("SecretRotationPending", "tls.crt of Secret "+ref.name+" cannot be parsed")
					secretStatus = append(secretStatus, st)
					continue
				}
				applied = r.presented(ctx, cr, addressed.Items, ref.ports, serial)
			}
			if ref.auth && (configPending || !stage.Files.Auth || len(servers) != int(cr.Spec.Replicas)) {
				applied = false
			}
			if ref.ca && (caPending || configPending || !stage.Files.CA) {
				applied = false
			}
			if applied {
				st.AppliedResourceVersion = st.ObservedResourceVersion
			} else {
				rotationPending = append(rotationPending, ref.name)
			}
		}
		secretStatus = append(secretStatus, st)
	}
	if configPending {
		fail("ConfigurationPending", "waiting for every server to load the new configuration")
	}
	if len(rotationPending) > 0 {
		fail("SecretRotationPending", "waiting for servers to use Secret "+strings.Join(rotationPending, ", "))
	}

	podsReady := PodsReadyCondition(cr, o)
	version, versions := Versions(cr, o)
	reconciled := found.condition(appliedMsg, cr.Generation)
	conds := []metav1.Condition{
		reconciled,
		podsReady,
		ClientServiceCondition(cr, o),
		RolloutCondition(cr, o, version),
		DegradedCondition(cr, o, podsReady),
	}
	if js := JetStreamCondition(cr, o); js != nil {
		conds = append(conds, *js)
	}
	conds = append(conds, ReadyCondition(cr, conds))

	newStatus := cr.Status.DeepCopy()
	newStatus.ObservedGeneration = cr.Generation
	newStatus.Endpoints = &natsv1alpha1.EndpointsStatus{Client: clientURL(cr)}
	newStatus.Version = version
	newStatus.Versions = versions
	newStatus.Secrets = secretStatus
	if !cr.Spec.JetStream.Enabled {
		meta.RemoveStatusCondition(&newStatus.Conditions, CondJetStreamAvailable)
	}
	if err := r.writeStatus(ctx, cr, newStatus, conds, now); err != nil {
		return ctrl.Result{}, err
	}
	if reconciled.Reason == "ApplyFailed" {
		return ctrl.Result{}, fmt.Errorf("%s", reconciled.Message)
	}
	resync := Resync
	if r.ResyncPeriod > 0 {
		resync = r.ResyncPeriod
	}
	return ctrl.Result{RequeueAfter: resync}, nil
}

// presented reports whether every server presents the certificate with this serial number on every port.
func (r *NatsServerClusterReconciler) presented(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, pods []corev1.Pod, ports []int, serial string) bool {
	if serial == "" || r.Health == nil {
		return false
	}
	for i := range int(cr.Spec.Replicas) {
		host := r.host(pods, render.PodName(cr, i))
		if host == "" {
			return false
		}
		for _, port := range ports {
			got, err := r.Health.TLSSerial(ctx, host, port, port != render.PortCluster)
			if err != nil || got.String() != serial {
				return false
			}
		}
	}
	return true
}

// writeStatus merges the conditions into the new status and writes it when something changed. The
// time of the health read alone is rewritten at most once per StampRefresh (READINESS-003).
func (r *NatsServerClusterReconciler) writeStatus(ctx context.Context, cr *natsv1alpha1.NatsServerCluster,
	newStatus *natsv1alpha1.NatsServerClusterStatus, conds []metav1.Condition, now time.Time) error {
	for _, c := range conds {
		old := meta.FindStatusCondition(newStatus.Conditions, c.Type)
		if old != nil && old.Status == c.Status && old.Reason == c.Reason && old.ObservedGeneration == c.ObservedGeneration &&
			stripStamp(old.Message) == stripStamp(c.Message) {
			if t, ok := stampTime(old.Message); old.Message == c.Message || (ok && now.Sub(t) < StampRefresh) {
				continue
			}
		}
		meta.SetStatusCondition(&newStatus.Conditions, c)
	}
	if equality.Semantic.DeepEqual(newStatus, &cr.Status) {
		return nil
	}
	base := cr.DeepCopy()
	cr.Status = *newStatus
	if err := r.Status().Patch(ctx, cr, client.MergeFrom(base)); err != nil {
		return err
	}
	r.emit(cr, transitions(base.Status.Conditions, newStatus.Conditions))
	return nil
}

// readFailed ends a reconcile whose guards cannot be evaluated: nothing is written but the reason,
// the other conditions keep their last values, and the returned error retries (RECONCILIATION-005).
func (r *NatsServerClusterReconciler) readFailed(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, what string, err error) (ctrl.Result, error) {
	msg := fmt.Sprintf("reading %s failed: %v", what, err)
	conds := []metav1.Condition{
		cond(CondReconciled, false, "ReadFailed", msg, cr.Generation),
		cond(CondReady, false, "ReadFailed", CondReconciled+": "+msg, cr.Generation),
	}
	if werr := r.writeStatus(ctx, cr, cr.Status.DeepCopy(), conds, r.now()); werr != nil {
		logf.FromContext(ctx).Error(werr, "Could not write the status")
	}
	return ctrl.Result{}, fmt.Errorf("%s", msg)
}

func stampTime(msg string) (time.Time, bool) {
	i := strings.Index(msg, "health read at ")
	if i < 0 {
		return time.Time{}, false
	}
	rest := msg[i+len("health read at "):]
	if j := strings.IndexAny(rest, ";"); j >= 0 {
		rest = rest[:j]
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(rest))
	return t, err == nil
}

func stripStamp(msg string) string {
	if i := strings.Index(msg, "health read at "); i >= 0 {
		return msg[:i]
	}
	return msg
}

func clientURL(cr *natsv1alpha1.NatsServerCluster) string {
	scheme := "nats"
	if render.EffectiveTLS(cr).Client != "" {
		scheme = "tls"
	}
	return fmt.Sprintf("%s://%s.%s.svc:%d", scheme, render.ClientServiceName(cr), cr.Namespace, render.PortClient)
}

// retryLimiter doubles the delay after every failed reconcile of a CR up to MaxRetryDelay.
func retryLimiter() workqueue.TypedRateLimiter[reconcile.Request] {
	return workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](5*time.Millisecond, MaxRetryDelay)
}

// SetupWithManager sets up the controller with the Manager (RECONCILIATION-009).
func (r *NatsServerClusterReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &natsv1alpha1.NatsServerCluster{}, secretIndex,
		func(o client.Object) []string { return secretNames(o.(*natsv1alpha1.NatsServerCluster)) }); err != nil {
		return err
	}
	bySecret := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		var list natsv1alpha1.NatsServerClusterList
		if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace()), client.MatchingFields{secretIndex: o.GetName()}); err != nil {
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(list.Items))
		for _, c := range list.Items {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: c.Namespace, Name: c.Name}})
		}
		return reqs
	})
	byPod := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		l := o.GetLabels()
		if l[render.LabelManagedBy] != render.ManagedByValue || l[render.LabelInstance] == "" {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: l[render.LabelInstance]}}}
	})
	workers := r.MaxConcurrentReconciles
	if workers <= 0 {
		workers = DefaultMaxConcurrentReconciles
	}
	return ctrl.NewControllerManagedBy(mgr).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: workers,
			RateLimiter:             retryLimiter(),
		}).
		For(&natsv1alpha1.NatsServerCluster{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&policyv1.PodDisruptionBudget{}).
		Watches(&corev1.Secret{}, bySecret).
		Watches(&corev1.Pod{}, byPod).
		Named("natsservercluster").
		Complete(r)
}
