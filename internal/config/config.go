package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const ConfigFileName = "ascii.yaml"

type ProcessConfig struct {
	Path           string                `yaml:"path"`
	Lang           string                `yaml:"lang"`
	Build          string                `yaml:"build"`
	Run            string                `yaml:"run"`
	Args           map[string][]string   `yaml:"args"`
	Restart        bool                  `yaml:"restart"`
	RestartMax     int                   `yaml:"restart_max"`
	RestartBackoff time.Duration         `yaml:"restart_backoff"`
	StopTimeout    time.Duration         `yaml:"stop_timeout"`
	Env            map[string]string     `yaml:"env"`
}

// ResolveRunCmd returns the full run command with args applied.
// If run command uses make, args are passed as ARGS="..." (Makefile convention).
// If run command is a direct binary/interpreter, args are appended directly.
func (p *ProcessConfig) ResolveRunCmd(profile string, extraArgs []string) string {
	var parts []string

	if profile != "" {
		if args, ok := p.Args[profile]; ok {
			parts = append(parts, args...)
		}
	} else if args, ok := p.Args["default"]; ok {
		parts = append(parts, args...)
	}

	parts = append(parts, extraArgs...)
	argsStr := strings.Join(parts, " ")

	if argsStr == "" {
		return p.Run
	}

	// make-based: pass as ARGS= variable so $(ARGS) in Makefile expands
	if strings.HasPrefix(p.Run, "make ") {
		return fmt.Sprintf(`%s ARGS=%s`, p.Run, shellQuote(argsStr))
	}

	// direct binary/interpreter: just append
	return p.Run + " " + argsStr
}

func shellQuote(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

type Config struct {
	Processes map[string]*ProcessConfig `yaml:"processes"`
}

// FindConfigPath walks up from dir looking for ascii.yaml.
func FindConfigPath(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(dir, ConfigFileName)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no %s found in %s or any parent directory", ConfigFileName, dir)
		}
		dir = parent
	}
}

// Load reads and parses ascii.yaml from the given path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	if cfg.Processes == nil {
		cfg.Processes = make(map[string]*ProcessConfig)
	}

	// apply defaults
	for name, proc := range cfg.Processes {
		if proc.StopTimeout == 0 {
			proc.StopTimeout = 120 * time.Second
		}
		if proc.RestartBackoff == 0 {
			proc.RestartBackoff = 5 * time.Second
		}
		if proc.Build == "" {
			proc.Build = "make build"
		}
		if proc.Run == "" {
			proc.Run = "make run"
		}
		if proc.Path == "" {
			return nil, fmt.Errorf("process %q: path is required", name)
		}
		// resolve relative paths against config file location
		if !filepath.IsAbs(proc.Path) {
			proc.Path = filepath.Join(filepath.Dir(path), proc.Path)
		}
	}

	return &cfg, nil
}

// Save writes the config back to ascii.yaml.
func Save(path string, cfg *Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	return os.WriteFile(path, data, 0644)
}

// AddProcess adds a new process to the config after validation.
func (c *Config) AddProcess(name string, proc *ProcessConfig) error {
	if _, exists := c.Processes[name]; exists {
		return fmt.Errorf("process %q already exists", name)
	}

	// validate path exists
	info, err := os.Stat(proc.Path)
	if err != nil {
		return fmt.Errorf("path %q: %w", proc.Path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("path %q is not a directory", proc.Path)
	}

	// check for Makefile
	makefile := filepath.Join(proc.Path, "Makefile")
	if _, err := os.Stat(makefile); err != nil {
		return fmt.Errorf("no Makefile found at %s — ascii requires a Makefile", proc.Path)
	}

	// detect language if not specified
	if proc.Lang == "" {
		proc.Lang = detectLang(proc.Path)
	}

	// apply defaults
	if proc.StopTimeout == 0 {
		proc.StopTimeout = 120 * time.Second
	}
	if proc.RestartBackoff == 0 {
		proc.RestartBackoff = 5 * time.Second
	}
	if proc.Build == "" {
		proc.Build = "make build"
	}
	if proc.Run == "" {
		proc.Run = "make run"
	}

	c.Processes[name] = proc
	return nil
}

func detectLang(path string) string {
	checks := []struct {
		file string
		lang string
	}{
		{"go.mod", "go"},
		{"pyproject.toml", "python"},
		{"requirements.txt", "python"},
		{"package.json", "typescript"},
		{"Cargo.toml", "rust"},
		{"CMakeLists.txt", "cpp"},
	}
	for _, check := range checks {
		if _, err := os.Stat(filepath.Join(path, check.file)); err == nil {
			return check.lang
		}
	}
	return "unknown"
}
