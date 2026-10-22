package cmd

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/leo/leo-cli/internal/config"
)

func TestRunDockerInspectResolvesAliasAndRendersTable(t *testing.T) {
	cfg := config.Config{Docker: config.DockerConfig{Registries: map[string]string{"ali": "registry.example.com"}}}
	var gotName string
	var gotArgs []string
	runner := func(_ context.Context, name string, args []string, stdout, _ io.Writer) error {
		gotName = name
		if len(gotArgs) == 0 {
			gotArgs = append([]string(nil), args...)
		}
		payload := `{"Name":"registry.example.com/team/app","Digest":"sha256:abc","Created":"2026-01-01T00:00:00Z","Architecture":"amd64","Os":"linux","Layers":["one","two"],"LayersData":[{"Size":1024},{"Size":1048576}]}`
		if len(args) > 1 && args[1] == "--config" {
			payload = `{"Config":{"ExposedPorts":{"8080/tcp":{}},"WorkingDir":"/app","Entrypoint":["/entrypoint.sh"],"Cmd":["/app/server"],"Labels":{"version":"1.0"}}}`
		}
		_, err := io.WriteString(stdout, payload)
		return err
	}
	var stdout bytes.Buffer
	err := runDockerInspect(context.Background(), cfg, "ali/team/app:latest", "linux/amd64", &stdout, io.Discard, runner)
	if err != nil {
		t.Fatalf("runDockerInspect() error = %v", err)
	}
	if gotName != "skopeo" {
		t.Fatalf("command = %q, want skopeo", gotName)
	}
	wantArgs := []string{"inspect", "--override-os", "linux", "--override-arch", "amd64", "docker://registry.example.com/team/app:latest"}
	if strings.Join(gotArgs, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("args = %#v, want %#v", gotArgs, wantArgs)
	}
	for _, want := range []string{"Name", "registry.example.com/team/app", "Digest", "sha256:abc", "Platform", "linux/amd64", "Layers", "2", "Size", "1.00 MiB (1049600 bytes)", "Exposed ports", "8080/tcp", "Entrypoint", "/entrypoint.sh", "Command", "/app/server", "Label version", "1.0"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout.String())
		}
	}
}

func TestFormatDockerSize(t *testing.T) {
	if got := formatDockerSize(86060446); got != "82.07 MiB" {
		t.Fatalf("formatDockerSize() = %q, want 82.07 MiB", got)
	}
}
