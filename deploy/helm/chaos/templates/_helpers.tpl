{{- define "chaos.name" -}}{{ .Release.Name | trunc 40 | trimSuffix "-" }}{{- end }}

{{- define "chaos.selector" -}}
app.kubernetes.io/name: chaos
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .part }}
{{- end }}

{{- define "chaos.labels" -}}
{{ include "chaos.selector" . }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
helm.sh/chart: {{ .root.Chart.Name }}-{{ .root.Chart.Version }}
{{- end }}

{{- define "chaos.publicUrl" -}}
{{- if .Values.publicUrl }}{{ .Values.publicUrl }}
{{- else }}https://{{ required "set host, the name people open, for example chaos.example.com" .Values.host }}
{{- end }}
{{- end }}

{{- define "chaos.tag" -}}{{ required "set images.tag, the version to install" .Values.images.tag }}{{- end }}

{{/* Settings of every pod: no root, no account of the cluster unless it needs one. */}}
{{- define "chaos.pod" -}}
securityContext:
  runAsNonRoot: true
  seccompProfile: { type: RuntimeDefault }
{{- with .Values.images.pullSecrets }}
imagePullSecrets:
{{- range . }}
  - name: {{ . }}
{{- end }}
{{- end }}
{{- end }}

{{/* For what answers requests: Kubernetes sends some for a moment after it told
the pod to stop, and they would fail. */}}
{{- define "chaos.lastRequests" -}}
lifecycle:
  preStop: { exec: { command: [sleep, "5"] } }
{{- end }}

{{- define "chaos.container" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities: { drop: [ALL] }
{{- end }}
