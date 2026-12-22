package scan

import (
	"testing"

	"github.com/dikshantdv/openEcr/internal/store"
)

func TestParseTrivyDedups(t *testing.T) {
	out := []byte(`{"Results":[
 {"Target":"alpine","Vulnerabilities":[
  {"VulnerabilityID":"CVE-1","PkgName":"openssl","InstalledVersion":"1.0","FixedVersion":"1.1","Severity":"CRITICAL","Title":"bad"},
  {"VulnerabilityID":"CVE-2","PkgName":"zlib","InstalledVersion":"1.2","Severity":"LOW"}]},
 {"Target":"other","Vulnerabilities":[
  {"VulnerabilityID":"CVE-1","PkgName":"openssl","InstalledVersion":"1.0","Severity":"CRITICAL"}]},
 {"Target":"none"}]}`)
	v, err := ParseTrivy(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 || v[0].ID != "CVE-1" || v[0].Fixed != "1.1" || v[1].Severity != "LOW" {
		t.Fatalf("got %+v", v)
	}
	sc := Summarize(Result{Digest: "sha256:x", Vulns: v})
	if sc.CountAtLeast("HIGH") != 1 || sc.CountAtLeast("LOW") != 2 || sc.CountAtLeast("CRITICAL") != 1 {
		t.Fatalf("counts: %+v", sc)
	}
	if _, err := ParseTrivy([]byte("nope")); err == nil {
		t.Fatal("garbage parsed")
	}
}

func TestShouldScan(t *testing.T) {
	image := []store.Ref{{Kind: "config"}, {Kind: "layer", MediaType: "application/vnd.oci.image.layer.v1.tar+gzip"}}
	index := []store.Ref{{Kind: "manifest"}}
	sig := []store.Ref{{Kind: "layer", MediaType: "application/vnd.dev.cosign.simplesigning.v1+json"}}
	referrer := []store.Ref{{Kind: "subject"}, {Kind: "layer", MediaType: "application/vnd.oci.image.layer.v1.tar"}}
	if !ShouldScan(image) || ShouldScan(index) || ShouldScan(sig) || ShouldScan(referrer) {
		t.Fatal("ShouldScan wrong")
	}
}
