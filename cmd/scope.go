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
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
)

// watchNamespaces parses --watch-namespaces (SECURITY-011): exactly "*" watches every namespace
// and returns nil; a comma-separated list of names restricts the cache to those namespaces.
// An empty list, an empty name or "*" combined with names is an error.
func watchNamespaces(s string) (map[string]cache.Config, error) {
	if s == "*" {
		return nil, nil
	}
	out := map[string]cache.Config{}
	for _, n := range strings.Split(s, ",") {
		n = strings.TrimSpace(n)
		if n == "" || n == "*" {
			return nil, errors.New(`--watch-namespaces must be exactly "*" or a list of namespace names`)
		}
		out[n] = cache.Config{}
	}
	return out, nil
}

// retentionUnsupported reports whether an API server of this version drops the StatefulSet field
// persistentVolumeClaimRetentionPolicy: the StatefulSetAutoDeletePVC gate is alpha and off before
// 1.27 and on by default from 1.27 (LIFECYCLE-013). Minor may carry a suffix such as "26+".
func retentionUnsupported(major, minor string) bool {
	ma, err1 := strconv.Atoi(strings.TrimRight(major, "+"))
	mi, err2 := strconv.Atoi(strings.TrimRight(minor, "+"))
	if err1 != nil || err2 != nil {
		return false
	}
	return ma == 1 && mi < 27
}

// resourcesFlag parses the JSON of a resources value of the chart (natsDefaults.resources,
// natsDefaults.reloaderResources). Unknown fields are errors, so that a typing mistake in the
// chart values stops the operator instead of being ignored.
func resourcesFlag(dst *corev1.ResourceRequirements) func(string) error {
	return func(s string) error {
		var v corev1.ResourceRequirements
		d := json.NewDecoder(strings.NewReader(s))
		d.DisallowUnknownFields()
		if err := d.Decode(&v); err != nil {
			return err
		}
		*dst = v
		return nil
	}
}
