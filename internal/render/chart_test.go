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
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

// readText returns a file of the repository without comment and emphasis marks and line breaks.
func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + p)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.NewReplacer("#", " ", "*", " ").Replace(string(b))
	return strings.Join(strings.Fields(s), " ")
}

func says(t *testing.T, files map[string][]string) {
	t.Helper()
	for file, texts := range files {
		s := readText(t, file)
		for _, want := range texts {
			if !strings.Contains(s, want) {
				t.Errorf("%s does not say: %s", file, want)
			}
		}
	}
}

// TestReadiness010ProbeWarning is the chart test of T-READINESS-010: the README, the comment in
// values.yaml and the release notes template carry the warning about the probe values.
func TestReadiness010ProbeWarning(t *testing.T) {
	says(t, map[string][]string{
		"charts/nats-operator/README.md": {
			"Changing any of these values restarts every NATS pod of every managed cluster",
			"The defaults are those of the official NATS Helm chart",
			"Why the liveness probe is `js-server-only` and not the full `/healthz` or `js-enabled-only`",
			"the whole cluster stayed in `CrashLoopBackOff`",
			"Why the values are here and not in the `NatsServerCluster`",
		},
		"charts/nats-operator/values.yaml": {
			"Changing any of these values restarts every NATS pod of every managed cluster",
		},
		"RELEASE_NOTES_TEMPLATE.md": {
			"`natsDefaults.probes`",
			"it restarts every NATS server pod of every managed cluster",
		},
	})
}

// T-LIFECYCLE-015: README, values.yaml and the release notes template name everything that restarts
// the servers of every cluster.
func TestLifecycle015RestartWarning(t *testing.T) {
	restarts := "restarts every NATS pod of every managed cluster"
	says(t, map[string][]string{
		"charts/nats-operator/README.md": {
			"Changing any value under `natsDefaults` " + restarts,
			"A new operator version that builds the pod template differently has the same effect",
		},
		"charts/nats-operator/values.yaml": {"changing any value under natsDefaults " + restarts},
		"RELEASE_NOTES_TEMPLATE.md": {
			"The pod template of the servers changed | yes / no",
			"A default of `natsDefaults` changed | yes / no",
			"The CRD changed | yes / no",
			"`natsDefaults.probes`, `natsDefaults.imageRepository`, `natsDefaults.reloaderImage`, `natsDefaults.resources`, `natsDefaults.reloaderResources`",
		},
	})
}

// The other statements the contract asks the README for.
func TestReadme(t *testing.T) {
	says(t, map[string][]string{"charts/nats-operator/README.md": {
		"The tag is `<spec.version>-alpine`",                                     // LIFECYCLE-019
		"the memory limit must be larger than `spec.jetstream.memoryStore.size`", // LIFECYCLE-019
		"raise `resources.limits.memory`",                                        // SECURITY-008
		"its memory grows with these namespaces",                                 // SECURITY-008
		"a client cannot create a stream with memory storage",                    // NETWORKING-010
		"does not make the servers ask clients for a certificate",                // NETWORKING-010
		"create a separate Service of your own",                                  // NETWORKING-002, RECONCILIATION-004
		"Do not edit the annotations of managed objects",                         // RECONCILIATION-011
		"in the same change, `spec.rollout.force: true`",                         // LIFECYCLE-006
		"Delete the pod of the stuck server",                                     // LIFECYCLE-006
	}})
}

// template renders the chart. It needs the helm binary and is skipped without it.
func template(t *testing.T, set ...string) ([]map[string]any, error) {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed")
	}
	args := []string{"template", "nats-operator", "../../charts/nats-operator", "-n", "ops"}
	for _, s := range set {
		args = append(args, "--set-json", s)
	}
	out, err := exec.Command(helm, args...).CombinedOutput()
	if err != nil {
		return nil, errors.New(string(out))
	}
	var objects []map[string]any
	for _, doc := range strings.Split(string(out), "\n---\n") {
		var o map[string]any
		if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
			t.Fatal(err)
		}
		if o["kind"] != nil {
			objects = append(objects, o)
		}
	}
	return objects, nil
}

func deployment(t *testing.T, objects []map[string]any) appsv1.Deployment {
	t.Helper()
	for _, o := range objects {
		if o["kind"] == "Deployment" {
			var d appsv1.Deployment
			b, _ := json.Marshal(o)
			if err := json.Unmarshal(b, &d); err != nil {
				t.Fatal(err)
			}
			return d
		}
	}
	t.Fatal("no Deployment")
	return appsv1.Deployment{}
}

// T-API-014: the default installation.
func TestAPI014Defaults(t *testing.T) {
	objects, err := template(t)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, o := range objects {
		kinds[o["kind"].(string)]++
	}
	if want := map[string]int{"Deployment": 1, "Service": 1, "ServiceAccount": 1, "ClusterRole": 1, "ClusterRoleBinding": 1,
		"Role": 1, "RoleBinding": 1}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("objects: %v", kinds)
	}
	d := deployment(t, objects)
	c := d.Spec.Template.Spec.Containers[0]
	want := []string{
		"--leader-elect", "--health-probe-bind-address=:8081", "--metrics-bind-address=:8080", "--metrics-secure=false",
		"--watch-namespaces=*", "--nats-image-repository=nats", "--reloader-image=natsio/nats-server-config-reloader:0.25.0",
		"--nats-resources={}",
		`--reloader-resources={"limits":{"cpu":"50m","memory":"32Mi"},"requests":{"cpu":"50m","memory":"32Mi"}}`,
		"--max-concurrent-reconciles=4",
		"--probe-startup-path=/healthz", "--probe-startup-period-seconds=10", "--probe-startup-failure-threshold=90",
		"--probe-readiness-path=/healthz?js-server-only=true", "--probe-readiness-period-seconds=10", "--probe-readiness-failure-threshold=3",
		"--probe-liveness-path=/healthz?js-server-only=true", "--probe-liveness-period-seconds=30", "--probe-liveness-failure-threshold=3",
	}
	if !reflect.DeepEqual(c.Args, want) {
		t.Fatalf("args:\n%s", strings.Join(c.Args, "\n"))
	}
	pod, sec := d.Spec.Template.Spec.SecurityContext, c.SecurityContext
	if *d.Spec.Replicas != 1 || !*pod.RunAsNonRoot || pod.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault ||
		!*sec.ReadOnlyRootFilesystem || *sec.AllowPrivilegeEscalation || !reflect.DeepEqual(sec.Capabilities.Drop, []corev1.Capability{"ALL"}) {
		t.Fatalf("security: %+v %+v", pod, sec)
	}
	// The defaults of the chart and of the code are the same, so a cluster does not depend on which one applies.
	var reloader corev1.ResourceRequirements
	if err := json.Unmarshal([]byte(strings.TrimPrefix(want[8], "--reloader-resources=")), &reloader); err != nil {
		t.Fatal(err)
	}
	code := DefaultOptions().ReloaderResources
	sameList(t, "requests", reloader.Requests, code.Requests)
	sameList(t, "limits", reloader.Limits, code.Limits)
}

// T-API-014: changed values reach the operator.
func TestAPI014ChangedValues(t *testing.T) {
	objects, err := template(t, `metrics.enabled=false`, `maxConcurrentReconciles=9`, `watchNamespaces=["a","b"]`,
		`natsDefaults.resources={"requests":{"cpu":1,"memory":"1Gi"},"limits":{"memory":"1Gi"}}`, `natsDefaults.reloaderResources=null`,
		`natsDefaults.imageRepository="r.example/nats"`, `replicaCount=2`)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objects {
		if o["kind"] == "Service" || o["kind"] == "ClusterRole" {
			t.Fatalf("unexpected %v", o["kind"])
		}
	}
	d := deployment(t, objects)
	args := strings.Join(d.Spec.Template.Spec.Containers[0].Args, "\n") + "\n"
	for _, want := range []string{"--metrics-bind-address=0\n", "--max-concurrent-reconciles=9\n", "--watch-namespaces=a,b\n",
		`--nats-resources={"limits":{"memory":"1Gi"},"requests":{"cpu":1,"memory":"1Gi"}}` + "\n", "--reloader-resources={}\n",
		"--nats-image-repository=r.example/nats\n"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in\n%s", want, args)
		}
	}
	if *d.Spec.Replicas != 2 {
		t.Errorf("replicas: %d", *d.Spec.Replicas)
	}
	for _, bad := range []string{`watchNamespaces=["*","a"]`, `watchNamespaces=[]`} {
		if _, err := template(t, bad); err == nil || !strings.Contains(err.Error(), "watchNamespaces") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
