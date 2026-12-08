package dns

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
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

const validRefs = `"accessKeySecretRef":{"name":"creds","key":"accessKey"},` +
	`"secretKeySecretRef":{"name":"creds","key":"secretKey"}`

func rawJSON(s string) *extapi.JSON {
	return &extapi.JSON{Raw: []byte(s)}
}

func TestParseConfig(t *testing.T) {
	tests := []struct {
		name        string
		cfg         *extapi.JSON
		env         string
		wantErr     []string // substrings that must all appear in the error
		wantRegion  string
		wantProject string
		wantTTL     int // 0: DefaultTTL
	}{
		{name: "nil config", cfg: nil, wantErr: []string{"solver config is missing"}},
		{name: "empty raw", cfg: rawJSON(""), wantErr: []string{"solver config is missing"}},
		{name: "whitespace raw", cfg: rawJSON("  \n"), wantErr: []string{"solver config is missing"}},
		{name: "invalid JSON", cfg: rawJSON(`{"region":`), wantErr: []string{"decoding solver config"}},
		{name: "JSON array", cfg: rawJSON(`[]`), wantErr: []string{"decoding solver config"}},
		{name: "trailing data", cfg: rawJSON(`{"region":"eu-de",` + validRefs + `} {}`), wantErr: []string{"unexpected data"}},
		{
			name:    "empty object reports every missing field",
			cfg:     rawJSON(`{}`),
			wantErr: []string{"accessKeySecretRef is required", "secretKeySecretRef is required"},
		},
		{name: "missing region defaults to eu-de", cfg: rawJSON(`{` + validRefs + `}`), wantRegion: "eu-de"},
		{name: "blank region defaults to eu-de", cfg: rawJSON(`{"region":"  ",` + validRefs + `}`), wantRegion: "eu-de"},
		{name: "empty string region defaults to eu-de", cfg: rawJSON(`{"region":"",` + validRefs + `}`), wantRegion: "eu-de"},
		{name: "unknown region", cfg: rawJSON(`{"region":"us-east-1",` + validRefs + `}`), wantErr: []string{`unsupported region "us-east-1"`, "eu-de, eu-nl"}},
		{name: "region is case sensitive", cfg: rawJSON(`{"region":"EU-DE",` + validRefs + `}`), wantErr: []string{"unsupported region"}},
		{name: "region host injection", cfg: rawJSON(`{"region":"evil.com/x?",` + validRefs + `}`), wantErr: []string{"unsupported region"}},
		{name: "unsupported eu-ch2", cfg: rawJSON(`{"region":"eu-ch2",` + validRefs + `}`), wantErr: []string{"unsupported region"}},
		{name: "unknown field (typo)", cfg: rawJSON(`{"regoin":"eu-de",` + validRefs + `}`), wantErr: []string{`unknown field "regoin"`}},
		{
			name:    "missing secret refs",
			cfg:     rawJSON(`{"region":"eu-de"}`),
			wantErr: []string{"accessKeySecretRef is required", "secretKeySecretRef is required"},
		},
		{
			name:    "null secret refs",
			cfg:     rawJSON(`{"region":"eu-de","accessKeySecretRef":null,"secretKeySecretRef":null}`),
			wantErr: []string{"accessKeySecretRef is required", "secretKeySecretRef is required"},
		},
		{
			name: "empty secret ref name and key",
			cfg: rawJSON(`{"region":"eu-de","accessKeySecretRef":{"name":"","key":" "},` +
				`"secretKeySecretRef":{"name":"creds"}}`),
			wantErr: []string{"accessKeySecretRef.name is required", "accessKeySecretRef.key is required", "secretKeySecretRef.key is required"},
		},
		{name: "valid eu-de", cfg: rawJSON(`{"region":"eu-de",` + validRefs + `}`), wantRegion: "eu-de"},
		{name: "valid eu-nl", cfg: rawJSON(`{"region":"eu-nl",` + validRefs + `}`), wantRegion: "eu-nl"},
		{name: "region is trimmed", cfg: rawJSON(`{"region":" eu-de ",` + validRefs + `}`), wantRegion: "eu-de"},
		{
			name: "projectName from config wins over env", env: "eu-de_env",
			cfg:        rawJSON(`{"region":"eu-de","projectName":" eu-de_cfg ",` + validRefs + `}`),
			wantRegion: "eu-de", wantProject: "eu-de_cfg",
		},
		{
			name: "projectName falls back to env", env: " eu-de_env ",
			cfg:        rawJSON(`{"region":"eu-de",` + validRefs + `}`),
			wantRegion: "eu-de", wantProject: "eu-de_env",
		},
		{
			name: "blank projectName falls back to env", env: "eu-de_env",
			cfg:        rawJSON(`{"region":"eu-de","projectName":"  ",` + validRefs + `}`),
			wantRegion: "eu-de", wantProject: "eu-de_env",
		},
		{name: "ttl is set", cfg: rawJSON(`{"ttl":60,` + validRefs + `}`), wantRegion: "eu-de", wantTTL: 60},
		{name: "ttl minimum", cfg: rawJSON(`{"ttl":1,` + validRefs + `}`), wantRegion: "eu-de", wantTTL: 1},
		{name: "ttl maximum", cfg: rawJSON(`{"ttl":86400,` + validRefs + `}`), wantRegion: "eu-de", wantTTL: 86400},
		{name: "ttl zero means default", cfg: rawJSON(`{"ttl":0,` + validRefs + `}`), wantRegion: "eu-de"},
		{name: "ttl negative", cfg: rawJSON(`{"ttl":-5,` + validRefs + `}`), wantErr: []string{"ttl -5 is out of range [1, 86400]"}},
		{name: "ttl too large", cfg: rawJSON(`{"ttl":86401,` + validRefs + `}`), wantErr: []string{"ttl 86401 is out of range"}},
		{name: "ttl as string", cfg: rawJSON(`{"ttl":"60",` + validRefs + `}`), wantErr: []string{"decoding solver config"}},
		{name: "ttl as fraction", cfg: rawJSON(`{"ttl":1.5,` + validRefs + `}`), wantErr: []string{"decoding solver config"}},
		{
			name:       "no projectName anywhere",
			cfg:        rawJSON(`{"region":"eu-de",` + validRefs + `}`),
			wantRegion: "eu-de", wantProject: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OS_PROJECT_NAME", tt.env)

			got, err := ParseConfig(tt.cfg)
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("ParseConfig() error = nil, want error containing %q", tt.wantErr)
				}
				for _, want := range tt.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("ParseConfig() error = %q, want it to contain %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseConfig() unexpected error: %v", err)
			}
			if got.Region != tt.wantRegion {
				t.Errorf("Region = %q, want %q", got.Region, tt.wantRegion)
			}
			if got.ProjectName != tt.wantProject {
				t.Errorf("ProjectName = %q, want %q", got.ProjectName, tt.wantProject)
			}
			wantTTL := tt.wantTTL
			if wantTTL == 0 {
				wantTTL = DefaultTTL
			}
			if got.TTL != wantTTL {
				t.Errorf("TTL = %d, want %d", got.TTL, wantTTL)
			}
			if got.AccessKeySecretRef == nil || got.AccessKeySecretRef.Key != "accessKey" ||
				got.SecretKeySecretRef == nil || got.SecretKeySecretRef.Key != "secretKey" {
				t.Errorf("secret refs not decoded: %+v / %+v", got.AccessKeySecretRef, got.SecretKeySecretRef)
			}
		})
	}
}

func TestParseConfigTestdata(t *testing.T) {
	t.Setenv("OS_PROJECT_NAME", "")
	raw, err := os.ReadFile("../../testdata/opentelekomcloud/config.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig(rawJSON(string(raw))); err != nil {
		t.Fatalf("conformance testdata config must be valid: %v", err)
	}
}

func TestIdentityEndpoint(t *testing.T) {
	for region, want := range map[string]string{
		"eu-de": "https://iam.eu-de.otc.t-systems.com:443/v3",
		"eu-nl": "https://iam.eu-nl.otc.t-systems.com:443/v3",
	} {
		got, err := identityEndpoint(region)
		if err != nil || got != want {
			t.Errorf("identityEndpoint(%q) = %q, %v; want %q", region, got, err, want)
		}
	}
	for _, region := range []string{"", "eu-ch2", "eu-de.evil.com", "EU-DE"} {
		if got, err := identityEndpoint(region); err == nil {
			t.Errorf("identityEndpoint(%q) = %q, want error", region, got)
		}
	}
}
