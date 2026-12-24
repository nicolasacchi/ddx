package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	cliconfig "github.com/nicolasacchi/clicore/config"
)

type Project struct {
	APIKey string `toml:"api_key"`
	AppKey string `toml:"app_key"`
	Site   string `toml:"site,omitempty"`
}

type Config struct {
	DefaultProject string              `toml:"default_project,omitempty"`
	Projects       map[string]*Project `toml:"projects,omitempty"`
}

func configFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ddx", "config.toml"), nil
}

// ErrNoConfig is returned by loadConfigFile when the config file does not
// exist. Callers tell it apart from a file that exists but cannot be read or
// parsed: the first is "nothing configured yet", the second must be reported.
var ErrNoConfig = errors.New("no config file found")

func loadConfigFile() (*Config, error) {
	path, err := configFilePath()
	if err != nil {
		return nil, err
	}
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNoConfig
		}
		return nil, fmt.Errorf("config file %s: %w", path, cliconfig.SafeParseError(err))
	}
	return &cfg, nil
}

// projectNames lists the configured project names, sorted, for error messages.
func projectNames(cfg *Config) string {
	if cfg == nil || len(cfg.Projects) == 0 {
		return "none configured"
	}
	names := make([]string, 0, len(cfg.Projects))
	for name := range cfg.Projects {
		names = append(names, name)
	}
	sort.Strings(names)
	return "available: " + strings.Join(names, ", ")
}

func saveConfigFile(cfg *Config) error {
	path, err := configFilePath()
	if err != nil {
		return err
	}
	// Atomic temp+rename (clicore) — replaces the O_TRUNC write so an
	// interrupted encode can't corrupt a config that already holds credentials.
	return cliconfig.SaveTOML(path, cfg)
}

// resolveProject returns the project named by --project, else the
// default_project, else nil when neither is set. A name that is not in the
// config is an error (never a silent fall-through to "no credentials").
func resolveProject(cfg *Config, projectFlag string) (*Project, error) {
	if cfg == nil {
		return nil, nil
	}
	name, source := projectFlag, "project"
	if name == "" {
		name, source = cfg.DefaultProject, "default_project"
	}
	if name == "" {
		return nil, nil
	}
	if p, ok := cfg.Projects[name]; ok && p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("%s %q not found in config (%s)", source, name, projectNames(cfg))
}

// Credentials holds resolved API key, App key, and site.
type Credentials struct {
	APIKey string
	AppKey string
	Site   string
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// LoadCredentials resolves credentials. Per field, first non-empty wins:
//
//  1. --api-key / --app-key / --site flags
//  2. the project named by an explicit --project flag
//  3. DD_API_KEY / DD_APP_KEY / DD_SITE env vars
//  4. the config file's default_project (only when no API key came from a
//     flag or the environment, so ambient env keys are never mixed with
//     another org's stored app key or site)
//
// An explicit --project beats the environment on purpose: typing
// "--project staging" with production keys exported in the shell must not
// silently talk to production. An unknown --project, an unknown
// default_project and an unreadable/malformed config file are errors.
func LoadCredentials(apiKeyFlag, appKeyFlag, siteFlag, projectFlag string) (*Credentials, error) {
	envAPI, envApp, envSite := os.Getenv("DD_API_KEY"), os.Getenv("DD_APP_KEY"), os.Getenv("DD_SITE")

	var project *Project
	switch {
	case projectFlag != "":
		cfg, err := loadConfigFile()
		if err != nil {
			return nil, fmt.Errorf("--project %q: %w", projectFlag, err)
		}
		if project, err = resolveProject(cfg, projectFlag); err != nil {
			return nil, err
		}
	case apiKeyFlag == "" && envAPI == "":
		cfg, err := loadConfigFile()
		if err != nil && !errors.Is(err, ErrNoConfig) {
			return nil, err
		}
		if project, err = resolveProject(cfg, ""); err != nil {
			return nil, err
		}
	}

	creds := &Credentials{}
	if projectFlag != "" {
		creds.APIKey = firstNonEmpty(apiKeyFlag, project.APIKey, envAPI)
		creds.AppKey = firstNonEmpty(appKeyFlag, project.AppKey, envApp)
		creds.Site = firstNonEmpty(siteFlag, project.Site, envSite)
	} else {
		if project == nil {
			project = &Project{}
		}
		creds.APIKey = firstNonEmpty(apiKeyFlag, envAPI, project.APIKey)
		creds.AppKey = firstNonEmpty(appKeyFlag, envApp, project.AppKey)
		creds.Site = firstNonEmpty(siteFlag, envSite, project.Site)
	}
	if creds.Site == "" {
		creds.Site = "datadoghq.eu"
	}

	if creds.APIKey == "" {
		return nil, fmt.Errorf("API key required: use --api-key flag, DD_API_KEY env var, or run 'ddx config add'")
	}
	if creds.AppKey == "" {
		return nil, fmt.Errorf("app key required: use --app-key flag, DD_APP_KEY env var, or run 'ddx config add'")
	}

	return creds, nil
}

func AddProject(name, apiKey, appKey, site string) error {
	cfg, err := loadConfigFile()
	if errors.Is(err, ErrNoConfig) {
		cfg, err = &Config{}, nil
	}
	if err != nil {
		// The file exists but cannot be read: refuse to overwrite it (it may
		// hold other projects' credentials).
		return err
	}
	if cfg.Projects == nil {
		cfg.Projects = make(map[string]*Project)
	}
	cfg.Projects[name] = &Project{
		APIKey: apiKey,
		AppKey: appKey,
		Site:   site,
	}
	if cfg.DefaultProject == "" {
		cfg.DefaultProject = name
	}
	return saveConfigFile(cfg)
}

func RemoveProject(name string) error {
	cfg, err := loadConfigFile()
	if err != nil {
		return err
	}
	if cfg.Projects == nil {
		return fmt.Errorf("project %q not found", name)
	}
	if _, ok := cfg.Projects[name]; !ok {
		return fmt.Errorf("project %q not found", name)
	}
	delete(cfg.Projects, name)
	if cfg.DefaultProject == name {
		// Deterministic successor: the alphabetically first remaining project.
		cfg.DefaultProject = ""
		for k := range cfg.Projects {
			if cfg.DefaultProject == "" || k < cfg.DefaultProject {
				cfg.DefaultProject = k
			}
		}
	}
	if len(cfg.Projects) == 0 {
		cfg.Projects = nil
	}
	return saveConfigFile(cfg)
}

func SetDefaultProject(name string) error {
	cfg, err := loadConfigFile()
	if err != nil {
		return err
	}
	if cfg.Projects == nil {
		return fmt.Errorf("project %q not found", name)
	}
	if _, ok := cfg.Projects[name]; !ok {
		return fmt.Errorf("project %q not found", name)
	}
	cfg.DefaultProject = name
	return saveConfigFile(cfg)
}

func ListProjects() (*Config, error) {
	return loadConfigFile()
}

func MaskKey(key string) string {
	if len(key) <= 10 {
		return "***"
	}
	return key[:8] + "***" + key[len(key)-4:]
}
