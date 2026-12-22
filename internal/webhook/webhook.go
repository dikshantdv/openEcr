// Package webhook queues and delivers event notifications to configured HTTP endpoints.
// Deliveries are stored first and sent by a background loop with retries, so a slow or
// broken receiver never slows down pushes.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/store"
)

// Event types.
const (
	ArtifactPushed  = "artifact.pushed"
	ArtifactDeleted = "artifact.deleted"
	ArtifactPulled  = "artifact.pulled"
	ScanCompleted   = "scan.completed"
	ScanFailed      = "scan.failed"
	QuotaExceeded   = "quota.exceeded"
)

var EventTypes = []string{ArtifactPushed, ArtifactDeleted, ArtifactPulled, ScanCompleted, ScanFailed, QuotaExceeded}

type Event struct {
	Type       string    `json:"type"`
	OccurredAt time.Time `json:"occurred_at"`
	Operator   string    `json:"operator,omitempty"`
	Project    string    `json:"project"`
	Repository string    `json:"repository"`
	Tag        string    `json:"tag,omitempty"`
	Digest     string    `json:"digest,omitempty"`
	Data       any       `json:"data,omitempty"`
}

const maxAttempts = 5

type Dispatcher struct {
	Store  *store.Store
	Log    *slog.Logger
	Client *http.Client
}

// Emit queues the event for every subscribed webhook. Errors are logged, never returned:
// notifications must not break the operation that caused them.
func (d *Dispatcher) Emit(ctx context.Context, ev Event) {
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	if ev.Project == "" {
		ev.Project = store.ProjectOf(ev.Repository)
	}
	hooks, err := d.Store.WebhooksFor(ctx, ev.Project, ev.Type)
	if err != nil {
		d.Log.Error("webhook lookup failed", "err", err)
		return
	}
	if len(hooks) == 0 {
		return
	}
	payload, _ := json.Marshal(ev)
	for _, h := range hooks {
		if err := d.Store.EnqueueDelivery(ctx, h.ID, ev.Type, string(payload)); err != nil {
			d.Log.Error("webhook enqueue failed", "webhook", h.ID, "err", err)
		}
	}
}

// Run delivers due webhooks until ctx ends.
func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		due, err := d.Store.DueDeliveries(ctx, 20)
		if err != nil {
			d.Log.Error("webhook queue read failed", "err", err)
			continue
		}
		for _, dl := range due {
			d.deliver(ctx, dl)
		}
	}
}

// Sign returns the X-Openecr-Signature value for a payload.
func Sign(secret, payload string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func (d *Dispatcher) deliver(ctx context.Context, dl store.Delivery) {
	attempts := dl.Attempts + 1
	code, err := d.post(ctx, dl)
	if err == nil {
		metrics.Webhooks.WithLabelValues("delivered").Inc()
		d.Store.UpdateDelivery(ctx, dl.ID, "delivered", attempts, code, "", time.Now())
		return
	}
	status, next := "pending", time.Now().Add(time.Duration(30<<(attempts-1))*time.Second)
	if attempts >= maxAttempts {
		status = "failed"
	}
	metrics.Webhooks.WithLabelValues("failed_attempt").Inc()
	d.Log.Warn("webhook delivery failed", "delivery", dl.ID, "url", dl.URL, "attempt", attempts, "err", err)
	d.Store.UpdateDelivery(ctx, dl.ID, status, attempts, code, err.Error(), next)
}

func (d *Dispatcher) post(ctx context.Context, dl store.Delivery) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dl.URL, bytes.NewBufferString(dl.Payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "openecr-webhook")
	req.Header.Set("X-Openecr-Event", dl.Event)
	req.Header.Set("X-Openecr-Delivery", strconv.FormatInt(dl.ID, 10))
	if dl.Secret != "" {
		req.Header.Set("X-Openecr-Signature", Sign(dl.Secret, dl.Payload))
	}
	client := d.Client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("receiver returned %s", resp.Status)
	}
	return resp.StatusCode, nil
}
