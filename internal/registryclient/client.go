// Package registryclient talks to Distribution's HTTP API from inside the private network.
// Distribution has no auth there, so this client never sends credentials.
package registryclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/dikshantdv/openEcr/internal/manifest"
)

var ErrNotFound = errors.New("not found in registry")

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func New(baseURL string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), HTTP: &http.Client{Timeout: 60 * time.Second}}
}

func (c *Client) do(ctx context.Context, method, path string, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, ErrNotFound
	}
	return resp, nil
}

// GetManifest fetches a manifest by tag or digest.
func (c *Client) GetManifest(ctx context.Context, repo, ref string) (mediaType, digest string, body []byte, err error) {
	resp, err := c.do(ctx, http.MethodGet, "/v2/"+repo+"/manifests/"+ref, manifest.Accept)
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", nil, fmt.Errorf("get manifest %s:%s: %s", repo, ref, resp.Status)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, manifest.MaxManifestLen+1))
	if err != nil {
		return "", "", nil, err
	}
	if len(body) > manifest.MaxManifestLen {
		return "", "", nil, errors.New("manifest too large")
	}
	mediaType, _, _ = mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return mediaType, resp.Header.Get("Docker-Content-Digest"), body, nil
}

// FetchManifest satisfies events.Fetcher.
func (c *Client) FetchManifest(ctx context.Context, repo, digest string) (string, []byte, error) {
	mt, _, body, err := c.GetManifest(ctx, repo, digest)
	return mt, body, err
}

// ResolveManifest returns the digest a tag (or digest) currently resolves to.
func (c *Client) ResolveManifest(ctx context.Context, repo, ref string) (digest, mediaType string, err error) {
	resp, err := c.do(ctx, http.MethodHead, "/v2/"+repo+"/manifests/"+ref, manifest.Accept)
	if err != nil {
		return "", "", err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("head manifest %s:%s: %s", repo, ref, resp.Status)
	}
	mediaType, _, _ = mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return resp.Header.Get("Docker-Content-Digest"), mediaType, nil
}

// DeleteManifest deletes a manifest by digest (removing all its tags) or untags a tag.
func (c *Client) DeleteManifest(ctx context.Context, repo, ref string) error {
	resp, err := c.do(ctx, http.MethodDelete, "/v2/"+repo+"/manifests/"+ref, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("delete %s:%s: %s", repo, ref, resp.Status)
	}
	return nil
}

// GetBlob reads a small blob (e.g. a signature payload), refusing anything over limit bytes.
func (c *Client) GetBlob(ctx context.Context, repo, digest string, limit int64) ([]byte, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v2/"+repo+"/blobs/"+digest, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("get blob %s@%s: %s", repo, digest, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("blob too large")
	}
	return b, nil
}
