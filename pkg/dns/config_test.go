package dns

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProjectNameConfiguration(t *testing.T) {
	cfg := OpenTelekomCloudDNSProviderConfig{}
	if err := json.Unmarshal([]byte(`{"region":"eu-de"}`), &cfg); err != nil {
		t.Fatalf("decoding solver config failed: %v", err)
	}

	if cfg.ProjectName != "" {
		t.Fatalf("expected projectName to be unset, got %q", cfg.ProjectName)
	}

	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("encoding solver config failed: %v", err)
	}

	if strings.Contains(string(encoded), "projectName") {
		t.Fatalf("projectName must not be introduced in the config when not set, got %s", encoded)
	}

	cfg = OpenTelekomCloudDNSProviderConfig{}
	if err := json.Unmarshal([]byte(`{"region":"eu-de","projectName":"my-project"}`), &cfg); err != nil {
		t.Fatalf("decoding solver config failed: %v", err)
	}

	if cfg.ProjectName != "my-project" {
		t.Fatalf("expected projectName to be my-project, got %q", cfg.ProjectName)
	}
}

func TestResolveProjectName(t *testing.T) {
	tests := []struct {
		name       string
		configName string
		envName    string
		want       string
	}{
		{name: "config wins over env", configName: "eu-de_fromconfig", envName: "eu-de_fromenv", want: "eu-de_fromconfig"},
		{name: "falls back to env", configName: "", envName: "eu-de_fromenv", want: "eu-de_fromenv"},
		{name: "both empty", configName: "", envName: "", want: ""},
		{name: "env is trimmed", configName: "", envName: "  eu-de_fromenv  ", want: "eu-de_fromenv"},
		{name: "config is trimmed", configName: "eu-de_fromconfig", envName: "  ", want: "eu-de_fromconfig"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OS_PROJECT_NAME", tt.envName)

			got := ResolveProjectName(OpenTelekomCloudDNSProviderConfig{ProjectName: tt.configName})
			if got != tt.want {
				t.Fatalf("ResolveProjectName() = %q, want %q", got, tt.want)
			}
		})
	}
}
