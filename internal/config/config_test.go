package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const twoProjects = `default_project = "production"

[projects.production]
api_key = "prod-api"
app_key = "prod-app"
site = "datadoghq.eu"

[projects.us]
api_key = "us-api"
app_key = "us-app"
site = "datadoghq.com"

[projects.nosite]
api_key = "ns-api"
app_key = "ns-app"
`

// setup points HOME at a temp dir, clears the DD_* env and optionally writes a
// config file. It returns the config file path.
func setup(t *testing.T, content string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DD_API_KEY", "")
	t.Setenv("DD_APP_KEY", "")
	t.Setenv("DD_SITE", "")
	path := filepath.Join(home, ".config", "ddx", "config.toml")
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestLoadCredentialsPrecedence(t *testing.T) {
	cases := []struct {
		name                       string
		config                     string
		env                        map[string]string
		apiFlag, appFlag, siteFlag string
		project                    string
		wantAPI, wantApp, wantSite string
		wantErr                    string
	}{
		{
			name:    "default project from config",
			config:  twoProjects,
			wantAPI: "prod-api", wantApp: "prod-app", wantSite: "datadoghq.eu",
		},
		{
			name:    "explicit project",
			config:  twoProjects,
			project: "us",
			wantAPI: "us-api", wantApp: "us-app", wantSite: "datadoghq.com",
		},
		{
			name:    "explicit project beats env",
			config:  twoProjects,
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app", "DD_SITE": "env.site"},
			project: "us",
			wantAPI: "us-api", wantApp: "us-app", wantSite: "datadoghq.com",
		},
		{
			name:    "explicit project with only DD_API_KEY in env still uses the project",
			config:  twoProjects,
			env:     map[string]string{"DD_API_KEY": "env-api"},
			project: "us",
			wantAPI: "us-api", wantApp: "us-app", wantSite: "datadoghq.com",
		},
		{
			name:    "flags beat explicit project",
			config:  twoProjects,
			project: "us",
			apiFlag: "flag-api", appFlag: "flag-app", siteFlag: "flag.site",
			wantAPI: "flag-api", wantApp: "flag-app", wantSite: "flag.site",
		},
		{
			name:    "explicit project without site falls back to env site",
			config:  twoProjects,
			env:     map[string]string{"DD_SITE": "us5.datadoghq.com"},
			project: "nosite",
			wantAPI: "ns-api", wantApp: "ns-app", wantSite: "us5.datadoghq.com",
		},
		{
			name:    "explicit project without site and no env defaults to eu",
			config:  twoProjects,
			project: "nosite",
			wantAPI: "ns-api", wantApp: "ns-app", wantSite: "datadoghq.eu",
		},
		{
			name:    "env beats default project",
			config:  twoProjects,
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app"},
			wantAPI: "env-api", wantApp: "env-app", wantSite: "datadoghq.eu",
		},
		{
			name:    "env keys are never mixed with the default project's site",
			config:  strings.Replace(twoProjects, `default_project = "production"`, `default_project = "us"`, 1),
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app"},
			wantAPI: "env-api", wantApp: "env-app", wantSite: "datadoghq.eu",
		},
		{
			name:    "env api key without app key does not borrow the default project's app key",
			config:  twoProjects,
			env:     map[string]string{"DD_API_KEY": "env-api"},
			wantErr: "App key required",
		},
		{
			name:    "default project with env app key and site overrides",
			config:  twoProjects,
			env:     map[string]string{"DD_APP_KEY": "env-app", "DD_SITE": "env.site"},
			wantAPI: "prod-api", wantApp: "env-app", wantSite: "env.site",
		},
		{
			name:    "flags beat env",
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app", "DD_SITE": "env.site"},
			apiFlag: "flag-api", appFlag: "flag-app", siteFlag: "flag.site",
			wantAPI: "flag-api", wantApp: "flag-app", wantSite: "flag.site",
		},
		{
			name:    "env only, no config file",
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app"},
			wantAPI: "env-api", wantApp: "env-app", wantSite: "datadoghq.eu",
		},
		{
			name:    "nothing configured",
			wantErr: "API key required",
		},
		{
			name:    "unknown explicit project names the alternatives",
			config:  twoProjects,
			project: "nope",
			wantErr: `project "nope" not found in config (available: nosite, production, us)`,
		},
		{
			name:    "unknown explicit project is an error even with env keys",
			config:  twoProjects,
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app"},
			project: "nope",
			wantErr: `project "nope" not found`,
		},
		{
			name:    "explicit project without a config file",
			project: "us",
			wantErr: `--project "us": no config file found`,
		},
		{
			name:    "unknown default_project",
			config:  "default_project = \"gone\"\n[projects.us]\napi_key = \"a\"\napp_key = \"b\"\n",
			wantErr: `default_project "gone" not found in config (available: us)`,
		},
		{
			name:    "malformed config is reported, not ignored",
			config:  "garbage = = [",
			wantErr: "config.toml",
		},
		{
			name:    "malformed config is reported for an explicit project",
			config:  "garbage = = [",
			project: "us",
			wantErr: "config.toml",
		},
		{
			name:    "malformed config does not block env credentials",
			config:  "garbage = = [",
			env:     map[string]string{"DD_API_KEY": "env-api", "DD_APP_KEY": "env-app"},
			wantAPI: "env-api", wantApp: "env-app", wantSite: "datadoghq.eu",
		},
		{
			name:    "config without default project and no --project",
			config:  "[projects.us]\napi_key = \"a\"\napp_key = \"b\"\n",
			wantErr: "API key required",
		},
		{
			name:    "project missing its app key",
			config:  "[projects.half]\napi_key = \"a\"\n",
			project: "half",
			wantErr: "App key required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setup(t, tc.config)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			creds, err := LoadCredentials(tc.apiFlag, tc.appFlag, tc.siteFlag, tc.project)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if creds.APIKey != tc.wantAPI || creds.AppKey != tc.wantApp || creds.Site != tc.wantSite {
				t.Fatalf("got %+v, want api=%q app=%q site=%q", *creds, tc.wantAPI, tc.wantApp, tc.wantSite)
			}
		})
	}
}

func TestAddProject(t *testing.T) {
	path := setup(t, "")

	if err := AddProject("first", "api1", "app1", "datadoghq.eu"); err != nil {
		t.Fatal(err)
	}
	if err := AddProject("second", "api2", "app2", "datadoghq.com"); err != nil {
		t.Fatal(err)
	}
	cfg, err := ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DefaultProject != "first" {
		t.Errorf("first project added must become the default, got %q", cfg.DefaultProject)
	}
	if len(cfg.Projects) != 2 || cfg.Projects["second"].APIKey != "api2" || cfg.Projects["second"].Site != "datadoghq.com" {
		t.Errorf("unexpected projects: %+v", cfg.Projects)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("config file holds credentials and must not be group/world accessible, got %v", perm)
	}

	// Re-adding an existing name replaces it and keeps the default.
	if err := AddProject("second", "api2b", "app2b", "datadoghq.eu"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = ListProjects()
	if cfg.Projects["second"].APIKey != "api2b" || cfg.DefaultProject != "first" {
		t.Errorf("replace failed: %+v default=%q", cfg.Projects["second"], cfg.DefaultProject)
	}
}

func TestAddProjectRefusesToOverwriteMalformedConfig(t *testing.T) {
	path := setup(t, "garbage = = [")
	err := AddProject("p", "a", "b", "datadoghq.eu")
	if err == nil || !strings.Contains(err.Error(), "config.toml") {
		t.Fatalf("want a parse error naming the file, got %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "garbage = = [" {
		t.Fatalf("malformed config was overwritten: %q", got)
	}
}

func TestRemoveProject(t *testing.T) {
	setup(t, twoProjects)

	if err := RemoveProject("nope"); err == nil || !strings.Contains(err.Error(), `project "nope" not found`) {
		t.Fatalf("want not found, got %v", err)
	}
	// Removing the default promotes the alphabetically first remaining project.
	if err := RemoveProject("production"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := ListProjects()
	if _, ok := cfg.Projects["production"]; ok || cfg.DefaultProject != "nosite" {
		t.Fatalf("after remove: default=%q projects=%v", cfg.DefaultProject, cfg.Projects)
	}
	// Removing a non-default project leaves the default alone.
	if err := RemoveProject("us"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = ListProjects()
	if cfg.DefaultProject != "nosite" || len(cfg.Projects) != 1 {
		t.Fatalf("after second remove: default=%q projects=%v", cfg.DefaultProject, cfg.Projects)
	}
	// Removing the last project clears the default.
	if err := RemoveProject("nosite"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = ListProjects()
	if cfg.DefaultProject != "" || len(cfg.Projects) != 0 {
		t.Fatalf("after last remove: default=%q projects=%v", cfg.DefaultProject, cfg.Projects)
	}
}

func TestSetDefaultProject(t *testing.T) {
	setup(t, twoProjects)
	if err := SetDefaultProject("us"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := ListProjects()
	if cfg.DefaultProject != "us" {
		t.Fatalf("default = %q", cfg.DefaultProject)
	}
	if err := SetDefaultProject("nope"); err == nil || !strings.Contains(err.Error(), `project "nope" not found`) {
		t.Fatalf("want not found, got %v", err)
	}
}

func TestNoConfigFile(t *testing.T) {
	setup(t, "")
	if _, err := ListProjects(); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("ListProjects: want ErrNoConfig, got %v", err)
	}
	if err := RemoveProject("x"); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("RemoveProject: want ErrNoConfig, got %v", err)
	}
	if err := SetDefaultProject("x"); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("SetDefaultProject: want ErrNoConfig, got %v", err)
	}
}

func TestMaskKey(t *testing.T) {
	for in, want := range map[string]string{
		"":                     "***",
		"short":                "***",
		"0123456789":           "***",
		"0123456789abcdef0123": "01234567***0123",
	} {
		if got := MaskKey(in); got != want {
			t.Errorf("MaskKey(%q) = %q, want %q", in, got, want)
		}
	}
}
