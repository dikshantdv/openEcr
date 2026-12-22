package manifest

import "testing"

const d1 = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
const d2 = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
const d3 = "sha256:3333333333333333333333333333333333333333333333333333333333333333"

func TestParseImageManifest(t *testing.T) {
	body := `{"schemaVersion":2,"mediaType":"` + DockerV2 + `",
	  "config":{"mediaType":"application/vnd.docker.container.image.v1+json","digest":"` + d1 + `","size":100},
	  "layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","digest":"` + d2 + `","size":2000}]}`
	refs, err := Parse(DockerV2, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0].Kind != KindConfig || refs[1].Kind != KindLayer || refs[1].Size != 2000 {
		t.Fatalf("unexpected refs %+v", refs)
	}
}

func TestParseIndexWithSubject(t *testing.T) {
	body := `{"schemaVersion":2,"mediaType":"` + OCIIndex + `",
	  "manifests":[{"mediaType":"` + OCIManifest + `","digest":"` + d1 + `","size":500},
	               {"mediaType":"` + OCIManifest + `","digest":"` + d2 + `","size":501}],
	  "subject":{"mediaType":"` + OCIManifest + `","digest":"` + d3 + `","size":10}}`
	refs, err := Parse("", []byte(body)) // media type taken from the document
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 3 || refs[0].Kind != KindManifest || refs[2].Kind != KindSubject {
		t.Fatalf("unexpected refs %+v", refs)
	}
}

func TestParseRejects(t *testing.T) {
	for name, body := range map[string]string{
		"bad json":       `{`,
		"schema v1":      `{"schemaVersion":1}`,
		"no config":      `{"schemaVersion":2,"mediaType":"` + OCIManifest + `","layers":[]}`,
		"invalid digest": `{"schemaVersion":2,"config":{"digest":"nope"}}`,
	} {
		if _, err := Parse("", []byte(body)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
