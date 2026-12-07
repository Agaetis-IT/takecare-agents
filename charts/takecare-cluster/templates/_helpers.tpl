{{- define "takecare-cluster.name" -}}takecare-cluster{{- end -}}

{{- define "takecare-cluster.labels" -}}
app.kubernetes.io/name: takecare-cluster
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: takecare
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{- define "takecare-cluster.selectorLabels" -}}
app.kubernetes.io/name: takecare-cluster
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
The front's image, TakeCare's own: the chart's appVersion unless a tag is
given. The release writes the pushed image's digest into images.digests
(docs/release.md): it is added to the image tagged with the chart's
appVersion, the one it was read from. Another tag is named by that tag alone.
*/}}
{{- define "takecare-cluster.frontImage" -}}
{{- $i := .Values.front.image -}}
{{- $tag := $i.tag | default .Chart.AppVersion -}}
{{- $ref := printf "%s/%s:%s" (.Values.global.imageRegistry | default $i.registry) $i.repository $tag -}}
{{- $digest := get (.Values.images.digests | default dict) $i.repository -}}
{{- if and $digest (eq $tag .Chart.AppVersion) -}}
{{- printf "%s@%s" $ref $digest -}}
{{- else -}}
{{- $ref -}}
{{- end -}}
{{- end -}}

{{/* The MCP server's pinned image, its registry replaced by a mirror. */}}
{{- define "takecare-cluster.serverImage" -}}
{{- $image := .Values.mcpServer.image -}}
{{- if .Values.global.imageRegistry -}}
{{- printf "%s/%s" .Values.global.imageRegistry (join "/" (rest (splitList "/" $image))) -}}
{{- else -}}
{{- $image -}}
{{- end -}}
{{- end -}}
