{{- define "mcp-relay.name" -}}
{{- printf "%s-mcp-relay" .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "mcp-relay.selectorLabels" -}}
app.kubernetes.io/name: mcp-relay
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
