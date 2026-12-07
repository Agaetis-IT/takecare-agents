{{/*
takecare.ownImage: one of TakeCare's own images, from its values (dict
"image" <registry, repository, tag> "root" $), with the global registry
override. Every own image goes through it. The release writes each pushed
image's digest into images.digests (docs/release.md): it is added to the
image tagged with the chart's appVersion, the one it was read from. An image
given another tag (a local build) is named by that tag alone.
*/}}
{{- define "takecare.ownImage" -}}
{{- $tag := .image.tag | default .root.Chart.AppVersion -}}
{{- $ref := printf "%s/%s:%s" (.root.Values.global.imageRegistry | default .image.registry) .image.repository $tag -}}
{{- $digest := get (.root.Values.images.digests | default dict) .image.repository -}}
{{- if and $digest (eq $tag .root.Chart.AppVersion) -}}
{{- printf "%s@%s" $ref $digest -}}
{{- else -}}
{{- $ref -}}
{{- end -}}
{{- end -}}

{{- define "takecare.labels" -}}
app.kubernetes.io/name: takecare
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: takecare
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{- define "takecare.operator.selectorLabels" -}}
app.kubernetes.io/name: takecare
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: operator
{{- end -}}

{{/* The Gateway the platform points at: the chart's unless a gatewayRef names another. */}}
{{- define "takecare.gatewayName" -}}
{{- .Values.platform.gateway.gatewayRef.name | default .Values.gateway.name -}}
{{- end -}}
{{- define "takecare.gatewayNamespace" -}}
{{- .Values.platform.gateway.gatewayRef.namespace | default .Release.Namespace -}}
{{- end -}}

{{/* Image with the global registry override applied to its first path element. */}}
{{- define "takecare.demoImage" -}}
{{- $image := .image -}}
{{- if .global.imageRegistry -}}
{{- $parts := splitList "/" $image -}}
{{- if gt (len $parts) 1 -}}
{{- printf "%s/%s" .global.imageRegistry (join "/" (rest $parts)) -}}
{{- else -}}
{{- printf "%s/%s" .global.imageRegistry $image -}}
{{- end -}}
{{- else -}}
{{- $image -}}
{{- end -}}
{{- end -}}
