package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestScaffoldDockerfileExposesConfiguredServers(t *testing.T) {
	dir := scaffoldProjectDir(t, "dockerports", "--http", "--fiber=false", "--no-grpc")

	src := readFile(t, filepath.Join(dir, "Dockerfile"))

	if !strings.Contains(src, "EXPOSE 9980") {
		t.Fatalf("Dockerfile does not expose the configured HTTP port:\n%s", src)
	}

	if strings.Contains(src, "EXPOSE 3000") || strings.Contains(src, "EXPOSE 44945") {
		t.Fatalf("Dockerfile exposes a server the project did not enable:\n%s", src)
	}
}
