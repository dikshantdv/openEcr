// Package events receives Distribution's webhook notifications and keeps the metadata
// database in step: manifests, tags, blob references, push and pull times.
package events

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dikshantdv/openEcr/internal/manifest"
	"github.com/dikshantdv/openEcr/internal/metrics"
	"github.com/dikshantdv/openEcr/internal/registryclient"
	"github.com/dikshantdv/openEcr/internal/scan"
	"github.com/dikshantdv/openEcr/internal/store"
)

// ErrManifestNotFound is what a Fetcher returns for a manifest that no longer exists.
var ErrManifestNotFound = registryclient.ErrNotFound

// Fetcher reads a manifest from Distribution.
type Fetcher interface {
	FetchManifest(ctx context.Context, repo, digest string) (mediaType string, body []byte, err error)
}

// Envelope and Event follow Distribution's notification format.
type Envelope struct {
	Events []Event `json:"events"`
}

type Event struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Action    string    `json:"action"` // push, pull, mount, delete
	Target    struct {
		MediaType  string `json:"mediaType"`
		Size       int64  `json:"size"`
		Length     int64  `json:"length"`
		Digest     string `json:"digest"`
		Repository string `json:"repository"`
		Tag        string `json:"tag"`
	} `json:"target"`
	Request struct {
		Addr      string `json:"addr"`
		UserAgent string `json:"useragent"`
	} `json:"request"`
}

type Handler struct {
	Store      *store.Store
	Fetcher    Fetcher
	Token      string
	Log        *slog.Logger
	ScanOnPush func() bool // nil = never
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(h.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var env Envelope
	if err := json.NewDecoder(io.LimitReader(r.Body, 10<<20)).Decode(&env); err != nil {
		http.Error(w, "bad envelope", http.StatusBadRequest)
		return
	}
	for _, ev := range env.Events {
		if err := h.Process(r.Context(), ev); err != nil {
			metrics.Events.WithLabelValues(ev.Action, "error").Inc()
			// A non-2xx makes Distribution retry the batch; processing is idempotent.
			h.Log.Error("event processing failed", "id", ev.ID, "action", ev.Action,
				"repo", ev.Target.Repository, "digest", ev.Target.Digest, "err", err)
			http.Error(w, "processing failed", http.StatusInternalServerError)
			return
		}
	}
	for _, ev := range env.Events {
		metrics.Events.WithLabelValues(ev.Action, "ok").Inc()
	}
	w.WriteHeader(http.StatusOK)
}

// Process applies one event to the database. Events already recorded are skipped.
func (h *Handler) Process(ctx context.Context, ev Event) error {
	if ev.ID == "" {
		return nil
	}
	if seen, err := h.Store.EventSeen(ctx, ev.ID); err != nil || seen {
		return err
	}
	t := ev.Target
	at := ev.Timestamp
	if at.IsZero() {
		at = time.Now()
	}
	size := max(t.Size, t.Length)

	switch ev.Action {
	case "push":
		if !manifest.IsManifest(t.MediaType) {
			break // blob pushes: references come from the manifest
		}
		if err := h.recordPush(ctx, ev, size, at); err != nil {
			return err
		}
	case "pull":
		if manifest.IsManifest(t.MediaType) {
			if err := h.Store.RecordPull(ctx, t.Repository, t.Digest, t.Tag, at); err != nil {
				return err
			}
		}
	case "delete":
		switch {
		case t.Tag != "":
			if err := h.Store.RecordTagDelete(ctx, t.Repository, t.Tag); err != nil {
				return err
			}
		case t.Digest != "":
			if err := h.Store.RecordManifestDelete(ctx, t.Repository, t.Digest); err != nil {
				return err
			}
		}
	}
	return h.Store.MarkEvent(ctx, store.EventRecord{
		ID: ev.ID, At: at, Action: ev.Action, Repository: t.Repository, Digest: t.Digest,
		MediaType: t.MediaType, Tag: t.Tag, Size: size, Addr: ev.Request.Addr, UserAgent: ev.Request.UserAgent,
	})
}

func (h *Handler) recordPush(ctx context.Context, ev Event, size int64, at time.Time) error {
	t := ev.Target
	m := store.Manifest{Repository: t.Repository, Digest: t.Digest, MediaType: t.MediaType, Size: size, RefsParsed: true}

	known, err := h.Store.HasManifest(ctx, t.Repository, t.Digest)
	if err != nil {
		return err
	}
	if !known {
		mt, body, err := h.Fetcher.FetchManifest(ctx, t.Repository, t.Digest)
		if errors.Is(err, ErrManifestNotFound) {
			h.Log.Warn("pushed manifest already gone; skipping", "repo", t.Repository, "digest", t.Digest)
			return nil
		}
		if err != nil {
			return fmt.Errorf("fetch manifest: %w", err)
		}
		if mt == "" {
			mt = t.MediaType
		}
		refs, err := manifest.Parse(mt, body)
		if err != nil {
			// Keep the manifest but flag it: GC must not delete blobs it cannot account for.
			h.Log.Error("manifest unparseable; GC will keep its blobs", "repo", t.Repository, "digest", t.Digest, "err", err)
			m.RefsParsed = false
		}
		for _, r := range refs {
			m.Refs = append(m.Refs, store.Ref{Digest: r.Digest, MediaType: r.MediaType, Kind: r.Kind, Size: r.Size})
		}
	}
	if err := h.Store.RecordManifestPush(ctx, m, t.Tag, at); err != nil {
		return err
	}
	if !known && h.ScanOnPush != nil && h.ScanOnPush() && scan.ShouldScan(m.Refs) {
		return h.Store.EnqueueScan(ctx, t.Repository, t.Digest, false)
	}
	return nil
}
