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
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"

	natsv1alpha1 "github.com/askripe/nats-operator/api/v1alpha1"
)

func list(kv ...string) corev1.ResourceList {
	out := corev1.ResourceList{}
	for i := 0; i < len(kv); i += 2 {
		out[corev1.ResourceName(kv[i])] = resource.MustParse(kv[i+1])
	}
	return out
}

func sameList(t *testing.T, what string, got, want corev1.ResourceList) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
	for k, w := range want {
		if g, ok := got[k]; !ok || g.Cmp(w) != 0 {
			t.Fatalf("%s %s: got %v, want %v", what, k, got, want)
		}
	}
}

// T-LIFECYCLE-019: spec.resources overrides the chart defaults value by value.
func TestLifecycle019Resources(t *testing.T) {
	type rr = corev1.ResourceRequirements
	for name, c := range map[string]struct {
		def  rr
		own  *rr
		want rr
	}{
		"nothing set": {},
		"chart only": {
			def:  rr{Requests: list("cpu", "100m"), Limits: list("memory", "1Gi")},
			want: rr{Requests: list("cpu", "100m"), Limits: list("memory", "1Gi")},
		},
		"CR only": {
			own:  &rr{Requests: list("cpu", "1"), Limits: list("cpu", "1")},
			want: rr{Requests: list("cpu", "1"), Limits: list("cpu", "1")},
		},
		"value by value": {
			def:  rr{Requests: list("cpu", "100m", "memory", "256Mi")},
			own:  &rr{Requests: list("memory", "1Gi"), Limits: list("memory", "1Gi")},
			want: rr{Requests: list("cpu", "100m", "memory", "1Gi"), Limits: list("memory", "1Gi")},
		},
		"request of the CR above the limit of the chart": {
			def:  rr{Limits: list("cpu", "500m")},
			own:  &rr{Requests: list("cpu", "1")},
			want: rr{Requests: list("cpu", "1"), Limits: list("cpu", "1")},
		},
		"limit of the CR below the request of the chart": {
			def:  rr{Requests: list("memory", "2Gi")},
			own:  &rr{Limits: list("memory", "1Gi")},
			want: rr{Requests: list("memory", "1Gi"), Limits: list("memory", "1Gi")},
		},
		"a contradiction inside the CR is left to the API server": {
			own:  &rr{Requests: list("cpu", "2"), Limits: list("cpu", "1")},
			want: rr{Requests: list("cpu", "2"), Limits: list("cpu", "1")},
		},
	} {
		t.Run(name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.NatsResources = c.def
			before := opts.NatsResources.DeepCopy()
			x := cr("events", 1)
			x.Spec.Resources = c.own
			got := container(StatefulSet(x, RenderConfig(x), opts, 0), "nats").Resources
			sameList(t, "requests", got.Requests, c.want.Requests)
			sameList(t, "limits", got.Limits, c.want.Limits)
			if !reflect.DeepEqual(before, &opts.NatsResources) {
				t.Fatalf("the chart defaults were changed: %v", opts.NatsResources)
			}
		})
	}
}

// T-LIFECYCLE-019: GOMEMLIMIT is 80 % of the memory limit from either source, in bytes.
func TestLifecycle019GoMemLimit(t *testing.T) {
	value := func(c corev1.Container) string {
		for _, e := range c.Env {
			if e.Name == "GOMEMLIMIT" {
				return e.Value
			}
		}
		return ""
	}
	x := cr("events", 1)
	if v := value(container(sts(x), "nats")); v != "" {
		t.Fatalf("no limit: %q", v)
	}
	x.Spec.Resources = &corev1.ResourceRequirements{Limits: list("memory", "1Gi")}
	s := sts(x)
	if v := value(container(s, "nats")); v != "858993459" {
		t.Fatalf("limit of the CR: %q", v)
	}
	if v := value(container(s, "reloader")); v != "" {
		t.Fatalf("reloader: %q", v)
	}
	opts := DefaultOptions()
	opts.NatsResources.Limits = list("memory", "100Mi")
	x.Spec.Resources = nil
	if v := value(container(StatefulSet(x, RenderConfig(x), opts, 0), "nats")); v != "83886080" {
		t.Fatalf("limit of the chart: %q", v)
	}
}

// T-LIFECYCLE-019: the reloader has equal requests and limits, so the pod can be Guaranteed.
func TestLifecycle019Reloader(t *testing.T) {
	x := cr("events", 3)
	x.Spec.Resources = &corev1.ResourceRequirements{Requests: list("cpu", "9")}
	got := container(sts(x), "reloader").Resources
	want := list("cpu", "50m", "memory", "32Mi")
	sameList(t, "requests", got.Requests, want)
	sameList(t, "limits", got.Limits, want)
}

// T-LIFECYCLE-019: scheduling and security fields are copied, the servers are spread over the nodes.
func TestLifecycle019PodFields(t *testing.T) {
	x := cr("events", 3)
	plain := sts(x).Spec.Template.Spec
	if plain.NodeSelector != nil || plain.Tolerations != nil || plain.Affinity != nil ||
		plain.ImagePullSecrets != nil || plain.SecurityContext != nil || plain.Containers[0].SecurityContext != nil {
		t.Fatalf("fields without a value must stay unset: %+v", plain)
	}
	x.Spec.NodeSelector = map[string]string{"disk": "ssd"}
	x.Spec.Tolerations = []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpExists}}
	x.Spec.Affinity = &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{}}
	x.Spec.ImagePullSecrets = []natsv1alpha1.SecretReference{{Name: "registry"}}
	x.Spec.PodSecurityContext = &corev1.PodSecurityContext{RunAsNonRoot: ptr.To(true)}
	x.Spec.SecurityContext = &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false)}
	p := sts(x).Spec.Template.Spec
	if !reflect.DeepEqual(p.NodeSelector, x.Spec.NodeSelector) || !reflect.DeepEqual(p.Tolerations, x.Spec.Tolerations) ||
		!reflect.DeepEqual(p.Affinity, x.Spec.Affinity) || !reflect.DeepEqual(p.SecurityContext, x.Spec.PodSecurityContext) {
		t.Fatalf("pod fields: %+v", p)
	}
	if len(p.ImagePullSecrets) != 1 || p.ImagePullSecrets[0].Name != "registry" {
		t.Fatalf("imagePullSecrets: %v", p.ImagePullSecrets)
	}
	for _, c := range p.Containers {
		if !reflect.DeepEqual(c.SecurityContext, x.Spec.SecurityContext) {
			t.Fatalf("securityContext of %s: %+v", c.Name, c.SecurityContext)
		}
	}

	if len(p.TopologySpreadConstraints) != 1 {
		t.Fatalf("spread: %v", p.TopologySpreadConstraints)
	}
	s := p.TopologySpreadConstraints[0]
	if s.TopologyKey != "kubernetes.io/hostname" || s.MaxSkew != 1 || s.WhenUnsatisfiable != corev1.ScheduleAnyway ||
		!reflect.DeepEqual(s.LabelSelector.MatchLabels, SelectorLabels(x)) {
		t.Fatalf("spread: %+v", s)
	}
	if one := sts(cr("events", 1)).Spec.Template.Spec.TopologySpreadConstraints; one != nil {
		t.Fatalf("one server needs no spread: %v", one)
	}
}

// T-LIFECYCLE-019: delays and timeouts of the probes.
func TestLifecycle019ProbeTimes(t *testing.T) {
	c := container(sts(cr("events", 1)), "nats")
	for _, p := range []*corev1.Probe{c.StartupProbe, c.ReadinessProbe, c.LivenessProbe} {
		if p.InitialDelaySeconds != 10 || p.TimeoutSeconds != 5 {
			t.Fatalf("probe: %+v", p)
		}
	}
}

// T-LIFECYCLE-020: one server may be unavailable, and a single server can be drained.
func TestLifecycle020DisruptionBudget(t *testing.T) {
	if b := PodDisruptionBudget(cr("events", 1)); b != nil {
		t.Fatalf("one server: %+v", b)
	}
	for _, n := range []int32{3, 5} {
		x := cr("events", n)
		b := PodDisruptionBudget(x)
		if b == nil || b.Spec.MaxUnavailable.IntValue() != 1 || b.Spec.MinAvailable != nil ||
			!reflect.DeepEqual(b.Spec.Selector.MatchLabels, SelectorLabels(x)) {
			t.Fatalf("%d servers: %+v", n, b)
		}
	}
}
