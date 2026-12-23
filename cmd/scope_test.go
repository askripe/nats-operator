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

package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestWatchNamespaces(t *testing.T) {
	if m, err := watchNamespaces("*"); err != nil || m != nil {
		t.Fatalf("* = cluster-wide: %v %v", m, err)
	}
	m, err := watchNamespaces("app-a, app-b")
	if err != nil || len(m) != 2 {
		t.Fatalf("list: %v %v", m, err)
	}
	if _, ok := m["app-b"]; !ok {
		t.Fatal("app-b missing")
	}
	for _, bad := range []string{"", "*,app-a", "app-a,", "app-a,*"} {
		if _, err := watchNamespaces(bad); err == nil {
			t.Fatalf("%q must fail", bad)
		}
	}
}

func TestRetentionUnsupported(t *testing.T) {
	for _, c := range []struct {
		major, minor string
		want         bool
	}{{"1", "26", true}, {"1", "26+", true}, {"1", "27", false}, {"1", "35", false}, {"1", "x", false}} {
		if got := retentionUnsupported(c.major, c.minor); got != c.want {
			t.Fatalf("%s.%s: %v", c.major, c.minor, got)
		}
	}
}

func TestResourcesFlag(t *testing.T) {
	got := corev1.ResourceRequirements{}
	set := resourcesFlag(&got)
	if err := set(`{"requests":{"cpu":"100m"},"limits":{"memory":"1Gi"}}`); err != nil {
		t.Fatal(err)
	}
	if got.Requests.Cpu().String() != "100m" || got.Limits.Memory().String() != "1Gi" {
		t.Fatalf("parsed: %+v", got)
	}
	if err := set(`{}`); err != nil || len(got.Requests)+len(got.Limits) != 0 {
		t.Fatalf("an empty value clears the defaults: %v %+v", err, got)
	}
	for _, bad := range []string{"", `{"request":{"cpu":"1"}}`, `{"requests":{"cpu":"much"}}`} {
		if err := set(bad); err == nil {
			t.Fatalf("%q must fail", bad)
		}
	}
}
