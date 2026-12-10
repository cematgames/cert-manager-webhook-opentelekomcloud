{{/* vim: set filetype=mustache: */}}
{{/*
Expand the name of the chart.
*/}}
{{- define "cert-manager-webhook-opentelekomcloud.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "cert-manager-webhook-opentelekomcloud.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "cert-manager-webhook-opentelekomcloud.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "cert-manager-webhook-opentelekomcloud.selfSignedIssuer" -}}
{{ printf "%s-selfsign" (include "cert-manager-webhook-opentelekomcloud.fullname" .) }}
{{- end -}}

{{- define "cert-manager-webhook-opentelekomcloud.rootCAIssuer" -}}
{{ printf "%s-ca" (include "cert-manager-webhook-opentelekomcloud.fullname" .) }}
{{- end -}}

{{- define "cert-manager-webhook-opentelekomcloud.rootCACertificate" -}}
{{ printf "%s-ca" (include "cert-manager-webhook-opentelekomcloud.fullname" .) }}
{{- end -}}

{{- define "cert-manager-webhook-opentelekomcloud.servingCertificate" -}}
{{ printf "%s-webhook-tls" (include "cert-manager-webhook-opentelekomcloud.fullname" .) }}
{{- end -}}

{{/*
Selector labels. They must not change between releases: a Deployment's
selector is immutable.
*/}}
{{- define "cert-manager-webhook-opentelekomcloud.selectorLabels" -}}
app.kubernetes.io/name: {{ include "cert-manager-webhook-opentelekomcloud.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/*
Common labels.
*/}}
{{- define "cert-manager-webhook-opentelekomcloud.labels" -}}
helm.sh/chart: {{ include "cert-manager-webhook-opentelekomcloud.chart" . }}
{{ include "cert-manager-webhook-opentelekomcloud.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/component: webhook
app.kubernetes.io/part-of: cert-manager
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Image reference: [registry/]repository:tag[@digest]. The tag defaults to the
chart's appVersion.
*/}}
{{- define "cert-manager-webhook-opentelekomcloud.image" -}}
{{- $repository := .Values.image.repository -}}
{{- with .Values.image.registry -}}
{{- $repository = printf "%s/%s" . $repository -}}
{{- end -}}
{{- $ref := printf "%s:%s" $repository (toString (default .Chart.AppVersion .Values.image.tag)) -}}
{{- with .Values.image.digest -}}
{{- $ref = printf "%s@%s" $ref . -}}
{{- end -}}
{{- $ref -}}
{{- end -}}
