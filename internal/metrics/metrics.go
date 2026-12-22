// Package metrics holds the gateway's Prometheus metrics.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	reg = prometheus.NewRegistry()

	Requests = counterVec("requests_total", "Client requests by method and status class.", "method", "code")
	Duration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "registry", Name: "request_duration_seconds", Help: "Client request latency.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 15, 60, 300},
	}, []string{"method"})
	Tokens       = counterVec("tokens_total", "Token requests by result (issued, denied, limited).", "result")
	Manifests    = counterVec("manifest_operations_total", "Manifest operations by op (push, pull, delete) and result.", "op", "result")
	Denials      = counterVec("policy_denials_total", "Requests refused by a policy.", "reason")
	Events       = counterVec("events_total", "Distribution notifications processed.", "action", "result")
	GCRuns       = counterVec("gc_runs_total", "Garbage collection runs by result.", "result")
	GCFreed      = counter("gc_freed_bytes_total", "Bytes freed by garbage collection.")
	GCDeleted    = counter("gc_deleted_blobs_total", "Blobs deleted by garbage collection.")
	Retention    = counterVec("retention_deletions_total", "Retention deletions by action.", "action")
	Scans        = counterVec("scans_total", "Vulnerability scans by status.", "status")
	Webhooks     = counterVec("webhook_deliveries_total", "Webhook delivery attempts by result.", "result")
	ProjectUsage = prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "registry", Name: "project_usage_bytes", Help: "Storage used per project."}, []string{"project"})
	ProjectQuota = prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "registry", Name: "project_quota_bytes", Help: "Storage quota per project (0 = unlimited)."}, []string{"project"})
)

func counterVec(name, help string, labels ...string) *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "registry", Name: name, Help: help}, labels)
}

func counter(name, help string) prometheus.Counter {
	return prometheus.NewCounter(prometheus.CounterOpts{Namespace: "registry", Name: name, Help: help})
}

func init() {
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		Requests, Duration, Tokens, Manifests, Denials, Events, GCRuns, GCFreed, GCDeleted, Retention, Scans,
		Webhooks, ProjectUsage, ProjectQuota)
}

func Handler() http.Handler { return promhttp.HandlerFor(reg, promhttp.HandlerOpts{}) }

// CodeClass turns 404 into "4xx".
func CodeClass(code int) string {
	if code < 100 || code > 599 {
		return "other"
	}
	return string(rune('0'+code/100)) + "xx"
}
