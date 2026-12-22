// Package manifest reads the references out of image manifests and indexes.
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	DockerV2       = "application/vnd.docker.distribution.manifest.v2+json"
	DockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	OCIManifest    = "application/vnd.oci.image.manifest.v1+json"
	OCIIndex       = "application/vnd.oci.image.index.v1+json"
	KindConfig     = "config"
	KindLayer      = "layer"
	KindManifest   = "manifest" // child of an index / manifest list
	KindSubject    = "subject"  // referrers (signatures, SBOMs) point at their subject
	MaxManifestLen = 4 << 20    // Distribution's own limit
)

var mediaTypes = []string{DockerV2, DockerList, OCIManifest, OCIIndex}

// Accept is the Accept header value for fetching any supported manifest.
var Accept = strings.Join(mediaTypes, ", ")

func IsManifest(mediaType string) bool { return slices.Contains(mediaTypes, mediaType) }

func IsIndex(mediaType string) bool { return mediaType == DockerList || mediaType == OCIIndex }

type Ref struct {
	Digest    string
	MediaType string
	Kind      string
	Size      int64
}

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

type document struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        *descriptor  `json:"config"`
	Layers        []descriptor `json:"layers"`
	Manifests     []descriptor `json:"manifests"`
	Subject       *descriptor  `json:"subject"`
}

var digestRe = regexp.MustCompile(`^[a-z0-9]+(?:[.+_-][a-z0-9]+)*:[a-zA-Z0-9=_-]+$`)

// Parse returns everything the manifest references. mediaType is the Content-Type the
// registry served; when empty, the document's own mediaType field is used.
func Parse(mediaType string, body []byte) ([]Ref, error) {
	var doc document
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	if doc.SchemaVersion != 2 {
		return nil, fmt.Errorf("unsupported schemaVersion %d", doc.SchemaVersion)
	}
	if mediaType == "" {
		mediaType = doc.MediaType
	}

	var refs []Ref
	add := func(kind string, d descriptor) error {
		if !digestRe.MatchString(d.Digest) {
			return fmt.Errorf("invalid %s digest %q", kind, d.Digest)
		}
		refs = append(refs, Ref{Digest: d.Digest, MediaType: d.MediaType, Kind: kind, Size: d.Size})
		return nil
	}

	if IsIndex(mediaType) || (mediaType == "" && len(doc.Manifests) > 0) {
		for _, d := range doc.Manifests {
			if err := add(KindManifest, d); err != nil {
				return nil, err
			}
		}
	} else {
		if doc.Config == nil {
			return nil, errors.New("image manifest has no config")
		}
		if err := add(KindConfig, *doc.Config); err != nil {
			return nil, err
		}
		for _, d := range doc.Layers {
			if err := add(KindLayer, d); err != nil {
				return nil, err
			}
		}
	}
	if doc.Subject != nil {
		if err := add(KindSubject, *doc.Subject); err != nil {
			return nil, err
		}
	}
	return refs, nil
}
