package homeserver

import (
	"os"
	"strings"
	"testing"

	"github.com/aros-utveckling/factory-hub/internal/images"
)

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestImageMountSetup(t *testing.T) {
	compose := read(t, "docker-compose.yml")
	doc := read(t, "../../docs/doc-deploy.md")
	for _, want := range []string{
		"propagation: rslave",
		"create_host_path: true",
		"target: /images",
		"${FACTORY_HUB_IMAGE_MOUNT:-./data/image-mount}",
		"FACTORY_HUB_IMAGE_DIR: ${FACTORY_HUB_IMAGE_DIR:-}",
	} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose lacks %q", want)
		}
	}
	if !strings.Contains(doc, images.MarkerName) {
		t.Errorf("doc-deploy.md lacks marker %q", images.MarkerName)
	}
	for _, v := range []string{"FACTORY_HUB_IMAGE_MOUNT", "FACTORY_HUB_IMAGE_DIR"} {
		if !strings.Contains(doc, v) {
			t.Errorf("doc-deploy.md lacks %s", v)
		}
	}
	if !strings.Contains(doc, "readTimeout") {
		t.Error("doc-deploy.md lacks the Traefik readTimeout note")
	}
}
