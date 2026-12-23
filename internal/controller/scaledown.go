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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
	"github.com/askripe/nats-operator/internal/health"
	"github.com/askripe/nats-operator/internal/render"
)

// ScaleDownGuard implements the checks of LIFECYCLE-010 before the StatefulSet is reduced from
// current to cr.Spec.Replicas servers. unread names the servers whose streams are not known, account
// is what is wrong with the system account Secret. Every server must be healthy: full healthz fails
// while a stream replica is behind, and a replica that stays behind the removed ones loses
// acknowledged messages. It returns "" when the reduction may start.
func ScaleDownGuard(cr *natsv1alpha1.NatsServerCluster, current int32, servers []ServerHealth, streams []health.Stream, unread []string, account string) string {
	target := cr.Spec.Replicas
	removed := map[string]bool{}
	for i := int(target); i < int(current); i++ {
		removed[render.PodName(cr, i)] = true
	}
	var problems []string
	for _, s := range streams {
		id := fmt.Sprintf("'%s > %s'", s.Account, s.Name)
		if s.Replicas > int(target) {
			problems = append(problems, fmt.Sprintf("stream %s has %d replicas", id, s.Replicas))
			continue
		}
		onlyRemoved := len(s.Servers) > 0
		for _, srv := range s.Servers {
			if !removed[srv] {
				onlyRemoved = false
			}
		}
		if onlyRemoved {
			problems = append(problems, fmt.Sprintf("stream %s has replicas only on servers to be removed", id))
		}
	}
	sort.Strings(problems)
	var unhealthy []string
	for _, s := range servers {
		// A server whose streams could not be read either is named once.
		named := slices.ContainsFunc(unread, func(u string) bool { return strings.HasPrefix(u, s.Pod+": ") })
		if !s.Full.OK && !named {
			unhealthy = append(unhealthy, "server "+s.Pod+" is not healthy: "+s.Full.Error)
		}
	}
	problems = append(unhealthy, problems...)
	if len(unread) > 0 {
		problems = append([]string{"stream placement unknown: " + strings.Join(unread, ", ")}, problems...)
	}
	if a := cr.Spec.ScaleDown; a == nil || a.Acknowledge == nil || *a.Acknowledge != target {
		problems = append(problems, fmt.Sprintf("spec.scaleDown.acknowledge must equal %d", target))
	}
	if account != "" {
		problems = append(problems, account)
	}
	return strings.Join(problems, "; ")
}

// uniqueStreams merges the stream reports of several servers by account and name.
func uniqueStreams(reports [][]health.Stream) []health.Stream {
	by := map[string]health.Stream{}
	for _, rep := range reports {
		for _, s := range rep {
			k := s.AccountID + "/" + s.Name
			cur, ok := by[k]
			if !ok || len(s.Servers) > len(cur.Servers) {
				by[k] = s
			}
		}
	}
	out := make([]health.Stream, 0, len(by))
	for _, s := range by {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Account+out[i].Name < out[j].Account+out[j].Name })
	return out
}

// Annotations on the StatefulSet that carry the peer removal state between reconciles.
const (
	AnnotationScaledFrom   = "nats.askripe.github.io/scaled-down-from"
	AnnotationRemovalAsked = "nats.askripe.github.io/peer-removal-requested"
)

// removalResend is how long the operator waits for a requested removal before it sends it again.
const removalResend = 60 * time.Second

// PeerRemoval is the result of one peer removal step.
type PeerRemoval struct {
	Done        bool
	Message     string
	Annotations map[string]string
}

// removePeers implements the removal part of LIFECYCLE-010: after the pods of the removed
// ordinals have terminated, it removes the servers from the JetStream meta group one at a time,
// from the highest ordinal, and waits for each removal before the next.
func (r *NatsServerClusterReconciler) removePeers(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, from int32,
	live map[string]string, pods []corev1.Pod, now time.Time) PeerRemoval {
	target := cr.Spec.Replicas
	keep := map[string]string{AnnotationScaledFrom: strconv.Itoa(int(from))}
	if asked := live[AnnotationRemovalAsked]; asked != "" {
		// Kept also when this reconcile learns nothing, so that a request is not repeated early.
		keep[AnnotationRemovalAsked] = asked
	}
	var running []string
	for _, p := range pods {
		if o := ordinal(p.Name); o >= int(target) && o < int(from) {
			running = append(running, p.Name)
		}
	}
	if len(running) > 0 {
		sort.Strings(running)
		return PeerRemoval{Message: "waiting for pods to terminate: " + strings.Join(running, ", "), Annotations: keep}
	}
	if r.Health == nil {
		return PeerRemoval{Message: "no health source", Annotations: keep}
	}
	host := fmt.Sprintf("%s.%s.%s.svc", render.PodName(cr, 0), render.HeadlessServiceName(cr), cr.Namespace)
	monitor := r.host(pods, render.PodName(cr, 0))
	if monitor == "" {
		return PeerRemoval{Message: "meta group unknown: " + render.PodName(cr, 0) + ": " + noPodIP, Annotations: keep}
	}
	group, err := r.Health.Meta(ctx, monitor)
	if err != nil {
		return PeerRemoval{Message: "meta group unknown: " + render.PodName(cr, 0) + ": " + err.Error(), Annotations: keep}
	}
	peers := map[string]bool{}
	for _, p := range group.Peers {
		peers[p] = true
	}
	next := ""
	for i := int(from) - 1; i >= int(target); i-- {
		if name := render.PodName(cr, i); peers[name] {
			next = name
			break
		}
	}
	if next == "" {
		if group.Size <= int(target) {
			return PeerRemoval{Done: true}
		}
		return PeerRemoval{Message: fmt.Sprintf("meta group has %d peers, target %d", group.Size, target), Annotations: keep}
	}
	if asked := live[AnnotationRemovalAsked]; asked != "" {
		parts := strings.SplitN(asked, "@", 2)
		if t, err := time.Parse(time.RFC3339, parts[len(parts)-1]); err == nil && parts[0] == next && now.Sub(t) < removalResend {
			return PeerRemoval{Message: "waiting for the removal of " + next, Annotations: keep}
		}
	}
	user, password, err := r.systemCredentials(ctx, cr)
	if err != nil {
		return PeerRemoval{Message: err.Error(), Annotations: keep}
	}
	scheme := "nats"
	if render.EffectiveTLS(cr).Client != "" {
		scheme = "tls"
	}
	url := fmt.Sprintf("%s://%s:%d", scheme, host, render.PortClient)
	var pinned []byte
	if scheme == "tls" {
		s := &corev1.Secret{}
		name := render.EffectiveTLS(cr).Client
		if err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: name}, s); err != nil {
			return PeerRemoval{Message: fmt.Sprintf("client TLS Secret %s: %v", name, err), Annotations: keep}
		}
		pinned = s.Data["tls.crt"]
	}
	var remover health.PeerRemover = health.NATSRemover{}
	if r.Remover != nil {
		remover = r.Remover
	}
	if err := remover.RemoveServer(ctx, url, user, password, next, pinned); err != nil {
		return PeerRemoval{Message: "removal of " + next + " failed: " + err.Error(), Annotations: keep}
	}
	keep[AnnotationRemovalAsked] = next + "@" + now.UTC().Format(time.RFC3339)
	return PeerRemoval{Message: "removing " + next + " from the JetStream meta group", Annotations: keep}
}

// readStreams reads the streams of the first n servers at the same time and names the servers whose
// streams are not known.
func (r *NatsServerClusterReconciler) readStreams(ctx context.Context, cr *natsv1alpha1.NatsServerCluster, pods []corev1.Pod, n int32) ([]health.Stream, []string) {
	reports, errs := make([][]health.Stream, n), make([]error, n)
	var wg sync.WaitGroup
	for i := range int(n) {
		host := r.host(pods, render.PodName(cr, i))
		if host == "" || r.Health == nil {
			errs[i] = errors.New(noPodIP)
			continue
		}
		wg.Go(func() { reports[i], errs[i] = r.Health.Streams(ctx, host) })
	}
	wg.Wait()
	var unread []string
	for i, err := range errs {
		if err != nil {
			unread = append(unread, fmt.Sprintf("%s: %v", render.PodName(cr, i), err))
		}
	}
	return uniqueStreams(reports), unread
}

// systemAccountError says what is wrong with spec.systemAccount.secretRef in the CR or its Secret.
type systemAccountError struct{ message string }

func (e systemAccountError) Error() string { return e.message }

// systemCredentials reads the keys user and password of spec.systemAccount.secretRef (API-012). The
// error is a systemAccountError when the user has to correct something, and a failed read otherwise.
func (r *NatsServerClusterReconciler) systemCredentials(ctx context.Context, cr *natsv1alpha1.NatsServerCluster) (string, string, error) {
	if cr.Spec.SystemAccount == nil {
		return "", "", systemAccountError{"spec.systemAccount.secretRef must name an existing Secret"}
	}
	name := cr.Spec.SystemAccount.SecretRef.Name
	s := &corev1.Secret{}
	err := r.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: name}, s)
	if apierrors.IsNotFound(err) {
		return "", "", systemAccountError{"spec.systemAccount.secretRef must name an existing Secret: " + name + " not found"}
	}
	if err != nil {
		return "", "", err
	}
	for _, k := range []string{"user", "password"} {
		if len(s.Data[k]) == 0 {
			return "", "", systemAccountError{"system account Secret " + name + " has no key " + k}
		}
	}
	return string(s.Data["user"]), string(s.Data["password"]), nil
}
