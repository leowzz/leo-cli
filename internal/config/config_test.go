package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEnsureCreatesDefaultConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")

	if err := Ensure(path); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	want := []string{"~/work"}
	if !reflect.DeepEqual(cfg.Repo.Roots, want) {
		t.Fatalf("roots = %#v, want %#v", cfg.Repo.Roots, want)
	}
	wantZones := []string{"+9", "+0"}
	if !reflect.DeepEqual(cfg.Time.Zones, wantZones) {
		t.Fatalf("time zones = %#v, want %#v", cfg.Time.Zones, wantZones)
	}
	if cfg.Clipboard.BaseURL != "http://127.0.0.1:8080" || cfg.Clipboard.Token != "" {
		t.Fatalf("clipboard config = %#v", cfg.Clipboard)
	}
	if cfg.Clipboard.SearchInterval != DefaultClipboardSearchInterval {
		t.Fatalf("clipboard search interval = %s, want %s", cfg.Clipboard.SearchInterval, DefaultClipboardSearchInterval)
	}
}

func TestEnsureDoesNotOverwriteExistingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := []byte("repo:\n  roots:\n    - /tmp/projects\n")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	if err := Ensure(path); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(got) != string(contents) {
		t.Fatalf("config was overwritten:\n%s", got)
	}
}

func TestLoadYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("repo:\n  roots:\n    - ~/work\n    - $PROJECTS\ndocker:\n  registries:\n    it: source-registry.example.com\n    t: mirror-registry.example.com\ntime:\n  zones:\n    - +9\n    - +0\nclipboard:\n  base_url: https://clip.example.com\n  token: secret-token\n  search_interval: 250ms\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	want := []string{"~/work", "$PROJECTS"}
	if !reflect.DeepEqual(cfg.Repo.Roots, want) {
		t.Fatalf("roots = %#v, want %#v", cfg.Repo.Roots, want)
	}

	wantRegistries := map[string]string{
		"it": "source-registry.example.com",
		"t":  "mirror-registry.example.com",
	}
	if !reflect.DeepEqual(cfg.Docker.Registries, wantRegistries) {
		t.Fatalf("docker registries = %#v, want %#v", cfg.Docker.Registries, wantRegistries)
	}

	wantZones := []string{"+9", "+0"}
	if !reflect.DeepEqual(cfg.Time.Zones, wantZones) {
		t.Fatalf("time zones = %#v, want %#v", cfg.Time.Zones, wantZones)
	}
	if cfg.Clipboard.BaseURL != "https://clip.example.com" || cfg.Clipboard.Token != "secret-token" {
		t.Fatalf("clipboard config = %#v", cfg.Clipboard)
	}
	if cfg.Clipboard.SearchInterval != 250*time.Millisecond {
		t.Fatalf("clipboard search interval = %s, want 250ms", cfg.Clipboard.SearchInterval)
	}
}

func TestLoadProjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := "proj:\n  demo_01:\n    logs:\n      - runtime/logs\n      - /docker-runtime\n  mc:\n    match: demo_01\n    logs:\n      - var/log\n"
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	want := map[string]ProjectConfig{
		"demo_01": {Logs: []string{"runtime/logs", "/docker-runtime"}},
		"mc":      {Match: "demo_01", Logs: []string{"var/log"}},
	}
	if !reflect.DeepEqual(cfg.Projects, want) {
		t.Fatalf("projects = %#v, want %#v", cfg.Projects, want)
	}
}

func TestLoadWithoutProjectsIsBackwardCompatible(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("repo:\n  roots:\n    - ~/work\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Projects != nil {
		t.Fatalf("projects = %#v, want nil", cfg.Projects)
	}
	if cfg.Clipboard.SearchInterval != DefaultClipboardSearchInterval {
		t.Fatalf("clipboard search interval = %s, want %s", cfg.Clipboard.SearchInterval, DefaultClipboardSearchInterval)
	}
}

func TestResolveGmailMailbox(t *testing.T) {
	const yamlHead = "otp:\n  accounts:\n    gmail:\n"
	const work = "        work:\n          email: work@example.com\n          app_password: test-work-password\n"
	const personal = "        personal:\n          email: personal@example.com\n          app_password: test-personal-password\n"
	const mailboxes = "      mailboxes:\n" + work + personal
	const prefix = "otp.accounts.gmail"
	workAccount := OTPAccount{Email: "work@example.com", AppPassword: "test-work-password"}
	personalAccount := OTPAccount{Email: "personal@example.com", AppPassword: "test-personal-password"}
	tests := []struct {
		name, settings, alias string
		account               OTPAccount
		path, wantErr         string
	}{
		{name: "legacy", settings: "      email: work@example.com\n      app_password: test-work-password\n", account: workAccount, path: prefix},
		{name: "only named mailbox", settings: "      mailboxes:\n" + work, account: workAccount, path: prefix + ".mailboxes.work"},
		{name: "configured default", settings: "      default_mailbox: personal\n" + mailboxes, account: personalAccount, path: prefix + ".mailboxes.personal"},
		{name: "override default", settings: "      default_mailbox: personal\n" + mailboxes, alias: "work", account: workAccount, path: prefix + ".mailboxes.work"},
		{name: "multiple with no default", settings: mailboxes, wantErr: "use --mailbox or set " + prefix + ".default_mailbox"},
		{name: "unknown explicit name", settings: "      default_mailbox: personal\n" + mailboxes, alias: "typo", wantErr: `mailbox "typo" is not configured`},
		{name: "unknown default", settings: "      default_mailbox: typo\n      mailboxes:\n" + work, wantErr: `mailbox "typo" is not configured`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(yamlHead+tt.settings), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			account, selectedPath, err := cfg.OTP.ResolveMailbox("gmail", tt.alias)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ResolveMailbox() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || account != tt.account || selectedPath != tt.path {
				t.Fatalf("ResolveMailbox() did not select the expected account at %q (selected path %q, error %v)", tt.path, selectedPath, err)
			}
		})
	}
}

func TestExpandPathExpandsHomeAndEnvironment(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PROJECTS", "src")

	got, err := ExpandPath("~/work/$PROJECTS")
	if err != nil {
		t.Fatalf("ExpandPath() error = %v", err)
	}

	want := filepath.Join(home, "work", "src")
	if got != want {
		t.Fatalf("ExpandPath() = %q, want %q", got, want)
	}
}

func TestExpandedRepoRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PROJECTS", "src")

	got, err := ExpandedRepoRoots(Config{
		Repo: RepoConfig{Roots: []string{"~/work", "$HOME/$PROJECTS"}},
	})
	if err != nil {
		t.Fatalf("ExpandedRepoRoots() error = %v", err)
	}

	want := []string{
		filepath.Join(home, "work"),
		filepath.Join(home, "src"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExpandedRepoRoots() = %#v, want %#v", got, want)
	}
}
