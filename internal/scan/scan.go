// Package scan runs Trivy against pushed images. The gateway keeps the queue; workers
// (the `scanner` command, in an image that has the trivy binary) claim jobs over the
// gateway's internal listener, scan straight from Distribution and report back.
package scan

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/store"
	"github.com/dikshantdv/openEcr/internal/webhook"
)

// ShouldScan decides whether a pushed manifest is a container image worth scanning
// (not an index, not a signature or other artifact).
func ShouldScan(refs []store.Ref) bool {
	layers := 0
	for _, r := range refs {
		switch r.Kind {
		case "manifest", "subject":
			return false
		case "layer":
			if strings.Contains(r.MediaType, "cosign") || strings.Contains(r.MediaType, "in-toto") {
				return false
			}
			if strings.Contains(r.MediaType, "tar") || strings.Contains(r.MediaType, "rootfs") {
				layers++
			}
		}
	}
	return layers > 0
}

type Job struct {
	Repository string `json:"repository"`
	Digest     string `json:"digest"`
}

type Result struct {
	Digest string                `json:"digest"`
	Error  string                `json:"error,omitempty"`
	Vulns  []store.Vulnerability `json:"vulnerabilities"`
}

// Summarize counts findings by severity and keeps the most severe first.
func Summarize(r Result) store.Scan {
	sc := store.Scan{Digest: r.Digest, Error: r.Error}
	rank := map[string]int{"CRITICAL": 0, "HIGH": 1, "MEDIUM": 2, "LOW": 3}
	for _, v := range r.Vulns {
		switch strings.ToUpper(v.Severity) {
		case "CRITICAL":
			sc.Critical++
		case "HIGH":
			sc.High++
		case "MEDIUM":
			sc.Medium++
		case "LOW":
			sc.Low++
		default:
			sc.Unknown++
		}
	}
	sc.Report = append([]store.Vulnerability(nil), r.Vulns...)
	sort.SliceStable(sc.Report, func(i, j int) bool {
		ri, ok := rank[strings.ToUpper(sc.Report[i].Severity)]
		if !ok {
			ri = 4
		}
		rj, ok := rank[strings.ToUpper(sc.Report[j].Severity)]
		if !ok {
			rj = 4
		}
		return ri < rj
	})
	if len(sc.Report) > 1000 {
		sc.Report = sc.Report[:1000]
	}
	return sc
}

// InternalHandler serves the worker endpoints on the gateway's internal listener.
type InternalHandler struct {
	Store    *store.Store
	Token    string
	Notifier interface {
		Emit(context.Context, webhook.Event)
	}
	Log *slog.Logger

	lastSeen atomic.Int64 // unix time of the last claim, i.e. a scanner is polling
}

// LastSeen is when a scanner last asked for work; zero if never since start.
func (h *InternalHandler) LastSeen() time.Time {
	if v := h.lastSeen.Load(); v > 0 {
		return time.Unix(v, 0).UTC()
	}
	return time.Time{}
}

func (h *InternalHandler) authorized(r *http.Request) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(got), []byte(h.Token)) == 1
}

func (h *InternalHandler) Claim(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	h.lastSeen.Store(time.Now().Unix())
	repo, digest, err := h.Store.ClaimScan(r.Context(), 30*time.Minute)
	if errors.Is(err, store.ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(Job{Repository: repo, Digest: digest})
}

func (h *InternalHandler) Report(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var res Result
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&res); err != nil || res.Digest == "" {
		http.Error(w, "bad result", http.StatusBadRequest)
		return
	}
	sc := Summarize(res)
	if err := h.Store.FinishScan(r.Context(), sc); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	full, _ := h.Store.ScanFor(r.Context(), res.Digest, false)
	ev := webhook.Event{Type: webhook.ScanCompleted, Digest: res.Digest,
		Data: map[string]int{"critical": sc.Critical, "high": sc.High, "medium": sc.Medium, "low": sc.Low}}
	status := "done"
	if res.Error != "" {
		ev.Type, ev.Data, status = webhook.ScanFailed, map[string]string{"error": res.Error}, "failed"
	}
	if full != nil {
		ev.Repository = full.Repository
	}
	metrics.Scans.WithLabelValues(status).Inc()
	h.Notifier.Emit(r.Context(), ev)
	h.Log.Info("scan finished", "digest", res.Digest, "status", status, "critical", sc.Critical, "high", sc.High)
	w.WriteHeader(http.StatusNoContent)
}

// Worker claims jobs from the gateway and runs trivy.
type Worker struct {
	GatewayURL string // gateway internal listener, e.g. http://gateway:8081
	Token      string
	Registry   string // Distribution host:port as trivy should reach it, e.g. registry:5000
	TrivyPath  string
	CacheDir   string
	Log        *slog.Logger
	HTTP       *http.Client
}

func (w *Worker) Run(ctx context.Context) error {
	if w.HTTP == nil {
		w.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	for {
		job, err := w.claim(ctx)
		if err != nil {
			w.Log.Warn("claim failed", "err", err)
		}
		if job == nil {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
			}
			continue
		}
		w.Log.Info("scanning", "repo", job.Repository, "digest", job.Digest)
		res := Result{Digest: job.Digest}
		vulns, err := w.trivy(ctx, job)
		if err != nil {
			res.Error = err.Error()
			w.Log.Error("scan failed", "digest", job.Digest, "err", err)
		}
		res.Vulns = vulns
		if res.Vulns == nil {
			res.Vulns = []store.Vulnerability{}
		}
		if err := w.report(ctx, res); err != nil {
			w.Log.Error("report failed", "digest", job.Digest, "err", err)
		}
	}
}

func (w *Worker) post(ctx context.Context, path string, body any) (*http.Response, error) {
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(w.GatewayURL, "/")+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+w.Token)
	req.Header.Set("Content-Type", "application/json")
	return w.HTTP.Do(req)
}

func (w *Worker) claim(ctx context.Context) (*Job, error) {
	resp, err := w.post(ctx, "/internal/scan/claim", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("claim: %s", resp.Status)
	}
	var j Job
	return &j, json.NewDecoder(resp.Body).Decode(&j)
}

func (w *Worker) report(ctx context.Context, res Result) error {
	resp, err := w.post(ctx, "/internal/scan/result", res)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("report: %s", resp.Status)
	}
	return nil
}

type trivyReport struct {
	Results []struct {
		Vulnerabilities []struct {
			VulnerabilityID  string `json:"VulnerabilityID"`
			PkgName          string `json:"PkgName"`
			InstalledVersion string `json:"InstalledVersion"`
			FixedVersion     string `json:"FixedVersion"`
			Severity         string `json:"Severity"`
			Title            string `json:"Title"`
		} `json:"Vulnerabilities"`
	} `json:"Results"`
}

// ParseTrivy reads trivy's JSON output, one entry per vulnerability and package.
func ParseTrivy(data []byte) ([]store.Vulnerability, error) {
	var rep trivyReport
	if err := json.Unmarshal(data, &rep); err != nil {
		return nil, fmt.Errorf("trivy output: %w", err)
	}
	seen := map[string]bool{}
	out := []store.Vulnerability{}
	for _, r := range rep.Results {
		for _, v := range r.Vulnerabilities {
			k := v.VulnerabilityID + "|" + v.PkgName + "|" + v.InstalledVersion
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, store.Vulnerability{ID: v.VulnerabilityID, Package: v.PkgName, Installed: v.InstalledVersion,
				Fixed: v.FixedVersion, Severity: v.Severity, Title: v.Title})
		}
	}
	return out, nil
}

func (w *Worker) trivy(ctx context.Context, job *Job) ([]store.Vulnerability, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	ref := w.Registry + "/" + job.Repository + "@" + job.Digest
	args := []string{"image", "--quiet", "--format", "json", "--scanners", "vuln", "--image-src", "remote", "--insecure", "--timeout", "15m"}
	if w.CacheDir != "" {
		args = append(args, "--cache-dir", w.CacheDir)
	}
	cmd := exec.CommandContext(ctx, w.TrivyPath, append(args, ref)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 500 {
			msg = msg[len(msg)-500:]
		}
		return nil, fmt.Errorf("trivy: %v: %s", err, msg)
	}
	return ParseTrivy(stdout.Bytes())
}
