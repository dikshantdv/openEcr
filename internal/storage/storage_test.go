package storage

import "testing"

func TestParseRegistryConfig(t *testing.T) {
	yml := []byte(`version: 0.1
storage:
  delete:
    enabled: true
  redirect:
    disable: false
  s3:
    region: auto
    bucket: images
    regionendpoint: https://acct.r2.cloudflarestorage.com
http:
  addr: :5000
`)
	cfg, err := ParseRegistryConfig(yml, []string{"REGISTRY_STORAGE_S3_ACCESSKEY=ak", "REGISTRY_STORAGE_S3_SECRETKEY=sk", "OTHER=1"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "s3" || cfg.Params["bucket"] != "images" || cfg.Params["accesskey"] != "ak" || cfg.Params["secretkey"] != "sk" {
		t.Fatalf("got %+v", cfg)
	}
	if _, err := ParseRegistryConfig([]byte("storage:\n  delete:\n    enabled: true\n"), nil); err == nil {
		t.Fatal("config without a driver accepted")
	}
	if _, err := ParseRegistryConfig([]byte("storage:\n  s3: {}\n  filesystem: {}\n"), nil); err == nil {
		t.Fatal("two drivers accepted")
	}
}
