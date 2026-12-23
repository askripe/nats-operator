{{- define "nats-operator.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "nats-operator.labels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{- define "nats-operator.selectorLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
control-plane: controller-manager
{{- end -}}

{{- define "nats-operator.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{/* Validates watchNamespaces (SECURITY-011) and returns "*" or the comma-separated list. */}}
{{- define "nats-operator.watchNamespaces" -}}
{{- $ns := .Values.watchNamespaces -}}
{{- if not (kindIs "slice" $ns) -}}
{{- fail "watchNamespaces must be a list: [\"*\"] or a list of namespace names" -}}
{{- end -}}
{{- if eq (len $ns) 0 -}}
{{- fail "watchNamespaces must not be empty: use [\"*\"] or a list of namespace names" -}}
{{- end -}}
{{- if and (has "*" $ns) (gt (len $ns) 1) -}}
{{- fail "watchNamespaces must be exactly [\"*\"] or a list of namespace names, not both" -}}
{{- end -}}
{{- range $ns -}}
{{- if not (regexMatch "^(\\*|[a-z0-9]([-a-z0-9]*[a-z0-9])?)$" .) -}}
{{- fail (printf "watchNamespaces: %q is not a namespace name" .) -}}
{{- end -}}
{{- end -}}
{{- join "," $ns -}}
{{- end -}}

{{/* Rules of the operator except the Lease (SECURITY-010). */}}
{{- define "nats-operator.rules" -}}
- apiGroups: ["nats.askripe.github.io"]
  resources: ["natsserverclusters"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["nats.askripe.github.io"]
  resources: ["natsserverclusters/status"]
  verbs: ["get", "update", "patch"]
- apiGroups: ["apps"]
  resources: ["statefulsets"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
- apiGroups: [""]
  resources: ["services", "configmaps"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
- apiGroups: ["policy"]
  resources: ["poddisruptionbudgets"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
- apiGroups: [""]
  resources: ["secrets", "pods", "persistentvolumeclaims"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["discovery.k8s.io"]
  resources: ["endpointslices"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["", "events.k8s.io"]
  resources: ["events"]
  verbs: ["create", "patch"]
- apiGroups: ["cert-manager.io"]
  resources: ["certificates"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
{{- end -}}
