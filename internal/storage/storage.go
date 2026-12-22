// Package storage opens the same storage backend Distribution uses, by reading
// Distribution's own config file. The GC needs it to delete blobs directly.
package storage

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/distribution/distribution/v3/registry/storage/driver"
	"github.com/distribution/distribution/v3/registry/storage/driver/factory"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/filesystem"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/s3-aws"
	"go.yaml.in/yaml/v3"
)

// Storage keys that are settings, not drivers.
var nonDriverKeys = map[string]bool{"delete": true, "redirect": true, "cache": true, "maintenance": true, "tag": true}

// DriverConfig is the storage driver name and its parameters.
type DriverConfig struct {
	Name   string
	Params map[string]any
}

// ParseRegistryConfig extracts the storage driver from a Distribution config file, applying
// the REGISTRY_STORAGE_<DRIVER>_<PARAM> environment overrides Distribution also honours.
func ParseRegistryConfig(data []byte, environ []string) (*DriverConfig, error) {
	var doc struct {
		Storage map[string]any `yaml:"storage"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse registry config: %w", err)
	}
	var cfg *DriverConfig
	for k, v := range doc.Storage {
		if nonDriverKeys[k] {
			continue
		}
		if cfg != nil {
			return nil, fmt.Errorf("registry config has more than one storage driver (%s, %s)", cfg.Name, k)
		}
		params := map[string]any{}
		if m, ok := v.(map[string]any); ok {
			params = m
		}
		cfg = &DriverConfig{Name: k, Params: params}
	}
	if cfg == nil {
		return nil, fmt.Errorf("registry config has no storage driver")
	}
	prefix := "REGISTRY_STORAGE_" + strings.ToUpper(strings.ReplaceAll(cfg.Name, "-", "")) + "_"
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, prefix) {
			cfg.Params[strings.ToLower(strings.TrimPrefix(k, prefix))] = v
		}
	}
	return cfg, nil
}

// Open builds the storage driver described in Distribution's config file.
func Open(ctx context.Context, registryConfigPath string) (driver.StorageDriver, error) {
	data, err := os.ReadFile(registryConfigPath)
	if err != nil {
		return nil, err
	}
	cfg, err := ParseRegistryConfig(data, os.Environ())
	if err != nil {
		return nil, err
	}
	return factory.Create(ctx, cfg.Name, cfg.Params)
}
