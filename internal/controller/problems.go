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
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// reconciledReasons are the reasons of a Reconciled condition that is False, the first one wins
// (READINESS-012).
var reconciledReasons = []string{
	"ReadFailed", "ApplyFailed", "SecretNotFound", "NameConflict", "StaleStorage", "ConfigurationPending", "SecretRotationPending",
}

type problem struct{ reason, message string }

// problems are what one reconcile found wrong.
type problems []problem

func (p *problems) add(reason, message string) {
	*p = append(*p, problem{reason, message})
}

// condition is Reconciled with the reason of the most important problem and, when there are several,
// the message of every one with its reason in the order of reconciledReasons (RECONCILIATION-005).
func (p problems) condition(applied string, gen int64) metav1.Condition {
	if len(p) == 0 {
		return cond(CondReconciled, true, "Applied", applied, gen)
	}
	sorted := slices.Clone(p)
	slices.SortStableFunc(sorted, func(a, b problem) int {
		return slices.Index(reconciledReasons, a.reason) - slices.Index(reconciledReasons, b.reason)
	})
	if len(sorted) == 1 {
		return cond(CondReconciled, false, sorted[0].reason, sorted[0].message, gen)
	}
	all := make([]string, 0, len(sorted))
	for _, x := range sorted {
		all = append(all, x.reason+": "+x.message)
	}
	return cond(CondReconciled, false, sorted[0].reason, strings.Join(all, "; "), gen)
}
