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
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

// Metrics per CR (LIFECYCLE-017). The controller-runtime metrics have no CR label.
var (
	reconcileErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "nats_operator_reconcile_errors_total",
		Help: "Reconciles of a NatsServerCluster that returned an error.",
	}, []string{"namespace", "name"})
	reconcileDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "nats_operator_reconcile_duration_seconds",
		Help:    "Duration of a reconcile of a NatsServerCluster.",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
	}, []string{"namespace", "name"})
)

func init() {
	metrics.Registry.MustRegister(reconcileErrors, reconcileDuration)
}

func observeReconcile(key types.NamespacedName, started time.Time, err error) {
	errs := reconcileErrors.WithLabelValues(key.Namespace, key.Name)
	if err != nil {
		errs.Inc()
	}
	reconcileDuration.WithLabelValues(key.Namespace, key.Name).Observe(time.Since(started).Seconds())
}

func forgetReconcile(key types.NamespacedName) {
	reconcileErrors.DeleteLabelValues(key.Namespace, key.Name)
	reconcileDuration.DeleteLabelValues(key.Namespace, key.Name)
}

// transition is an Event for a change between two sets of conditions.
type transition struct {
	eventType, reason, message string
}

// transitions lists the Events of LIFECYCLE-017 that follow from conditions: a rollout or a
// scale-down that became blocked, and every status change of Ready.
func transitions(before, after []metav1.Condition) []transition {
	var out []transition
	now := meta.FindStatusCondition(after, CondRolloutComplete)
	was := meta.FindStatusCondition(before, CondRolloutComplete)
	if now != nil && (now.Reason == "RolloutBlocked" || now.Reason == "ScaleDownBlocked") &&
		(was == nil || was.Reason != now.Reason) {
		out = append(out, transition{corev1.EventTypeWarning, now.Reason, now.Message})
	}
	now = meta.FindStatusCondition(after, CondReady)
	was = meta.FindStatusCondition(before, CondReady)
	if now == nil || (was != nil && was.Status == now.Status) || (was == nil && now.Status != metav1.ConditionTrue) {
		return out
	}
	if now.Status == metav1.ConditionTrue {
		return append(out, transition{corev1.EventTypeNormal, "Ready", now.Message})
	}
	return append(out, transition{corev1.EventTypeWarning, "NotReady", now.Reason + ": " + now.Message})
}

func (r *NatsServerClusterReconciler) emit(cr *natsv1alpha1.NatsServerCluster, list []transition) {
	if r.Recorder == nil {
		return
	}
	for _, t := range list {
		r.Recorder.Eventf(cr, nil, t.eventType, t.reason, t.reason, "%s", t.message)
	}
}
