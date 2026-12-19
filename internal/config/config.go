// Package config reads space.yaml: the description of one project's dev environment on a space.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileNames are looked for in the current folder and then each parent, like git does.
var FileNames = []string{"space.yaml", "space.yml"}

// Config is one space.yaml. The same structure, as JSON, is what the laptop hands to the space.
type Config struct {
	// Space is the name the space has in Tream Spaces.
	Space string `yaml:"space" json:"space"`
	// Host is the SSH host alias. Default: space-<Space>, the alias the Spaces app generates.
	Host string `yaml:"host" json:"host"`
	// Name identifies this project on the space (tmux session, sync session). Default: the folder name.
	Name string `yaml:"name" json:"name"`
	// RemoteDir is where the project lives on the space. Default: ~/code/<folder name>.
	RemoteDir string    `yaml:"remote_dir" json:"remote_dir"`
	Sync      Sync      `yaml:"sync" json:"sync"`
	Ports     []int     `yaml:"ports" json:"ports"`
	Docker    []Compose `yaml:"docker" json:"docker"`
	Services  []Service `yaml:"services" json:"services"`

	// LocalDir is the folder that holds space.yaml. Not part of the file.
	LocalDir string `yaml:"-" json:"-"`
}

// Sync keeps LocalDir and RemoteDir identical in both directions, using Mutagen.
type Sync struct {
	Enabled *bool    `yaml:"enabled" json:"enabled,omitempty"`
	Ignore  []string `yaml:"ignore" json:"ignore,omitempty"`
}

// On reports whether syncing is wanted. It is unless the file says `enabled: false`.
func (s Sync) On() bool { return s.Enabled == nil || *s.Enabled }

// Compose is one `docker compose up` to keep running on the space.
type Compose struct {
	Dir      string   `yaml:"dir" json:"dir"`
	Profiles []string `yaml:"profiles" json:"profiles,omitempty"`
	Build    bool     `yaml:"build" json:"build,omitempty"`
}

// Service is one long-running command, kept in its own tmux window on the space.
type Service struct {
	Name string `yaml:"name" json:"name"`
	// Dir is relative to the project root.
	Dir string `yaml:"dir" json:"dir"`
	// Before runs ahead of Run whenever the service is started by hand or by `space up`
	// (not when it restarts because a watched file changed).
	Before string `yaml:"before" json:"before,omitempty"`
	Run    string `yaml:"run" json:"run"`
	// Port is what the service listens on. It is forwarded to the laptop and used to tell "ready".
	Port int `yaml:"port" json:"port,omitempty"`
	// Reload lists files and folders, relative to Dir. A change under any of them restarts the service.
	Reload []string          `yaml:"reload" json:"reload,omitempty"`
	Env    map[string]string `yaml:"env" json:"env,omitempty"`
}

var (
	spaceNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,28}[a-z0-9]$`)
	nameRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	hostRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	notNameRe   = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// Find returns the path of the nearest space.yaml at or above dir.
func Find(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		for _, name := range FileNames {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no space.yaml here or in any parent folder (run `space init` to create one)")
		}
		dir = parent
	}
}

// Load reads and checks a space.yaml, filling in defaults.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	cfg, err := parse(data, filepath.Dir(abs), os.Getenv(SpaceEnv))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// SpaceEnv names the environment variable that sets `space:`, overriding the file. A space.yaml
// shared by a team describes the project; which space to run it on is each person's own.
const SpaceEnv = "SPACE_NAME"

// Parse is Load for bytes already in memory. localDir is the folder the file sits in.
func Parse(data []byte, localDir string) (*Config, error) {
	return parse(data, localDir, "")
}

func parse(data []byte, localDir, space string) (*Config, error) {
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true) // a misspelt key is an error, not something silently ignored
	if err := decoder.Decode(&cfg); err != nil {
		return nil, err
	}
	cfg.LocalDir = localDir
	if space != "" {
		cfg.Space = space
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	folder := filepath.Base(c.LocalDir)
	if c.Host == "" && c.Space != "" {
		c.Host = "space-" + c.Space
	}
	if c.Name == "" {
		c.Name = strings.Trim(notNameRe.ReplaceAllString(strings.ToLower(folder), "-"), "-")
	}
	if c.RemoteDir == "" {
		c.RemoteDir = "~/code/" + folder
	}
	for i := range c.Services {
		if c.Services[i].Dir == "" {
			c.Services[i].Dir = "."
		}
	}
	for i := range c.Docker {
		if c.Docker[i].Dir == "" {
			c.Docker[i].Dir = "."
		}
	}
}

// Validate reports every problem at once, so a file is fixed in one pass.
func (c *Config) Validate() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if c.Space == "" {
		add("space: required (the name of your space in Tream Spaces; set it here or in the %s environment variable)", SpaceEnv)
	} else if !spaceNameRe.MatchString(c.Space) {
		add("space: %q is not a valid space name", c.Space)
	}
	if c.Host != "" && !hostRe.MatchString(c.Host) {
		add("host: %q is not a valid SSH host alias", c.Host)
	}
	if !nameRe.MatchString(c.Name) {
		add("name: %q must be lowercase letters, digits, - or _ (set `name:` if the folder name does not fit)", c.Name)
	}
	if !strings.HasPrefix(c.RemoteDir, "~/") && !strings.HasPrefix(c.RemoteDir, "/") {
		add("remote_dir: %q must start with ~/ or /", c.RemoteDir)
	}
	for _, port := range c.Ports {
		if !validPort(port) {
			add("ports: %d is not a port number", port)
		}
	}
	for i, compose := range c.Docker {
		if !relative(compose.Dir) {
			add("docker[%d].dir: %q must be a path inside the project", i, compose.Dir)
		}
	}

	seen := map[string]bool{}
	ports := map[int]string{}
	for i, svc := range c.Services {
		label := fmt.Sprintf("services[%d]", i)
		switch {
		case svc.Name == "":
			add("%s.name: required", label)
		case !nameRe.MatchString(svc.Name):
			add("%s.name: %q must be lowercase letters, digits, - or _", label, svc.Name)
		case seen[svc.Name]:
			add("%s.name: %q is used twice", label, svc.Name)
		default:
			label = "service " + svc.Name
		}
		seen[svc.Name] = true
		if strings.TrimSpace(svc.Run) == "" {
			add("%s: run is required", label)
		}
		if !relative(svc.Dir) {
			add("%s: dir %q must be a path inside the project", label, svc.Dir)
		}
		if svc.Port != 0 {
			if !validPort(svc.Port) {
				add("%s: port %d is not a port number", label, svc.Port)
			} else if other, taken := ports[svc.Port]; taken {
				add("%s: port %d is already used by service %s", label, svc.Port, other)
			} else {
				ports[svc.Port] = svc.Name
			}
		}
		for _, path := range svc.Reload {
			if strings.TrimSpace(path) == "" || filepath.IsAbs(path) {
				add("%s: reload path %q must be relative to the service's dir", label, path)
			}
		}
		for key := range svc.Env {
			if key == "" || strings.ContainsAny(key, "= \t") {
				add("%s: env name %q is not valid", label, key)
			}
		}
	}

	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

// ForwardPorts is every port that should answer on the laptop: `ports` plus each service's own.
func (c *Config) ForwardPorts() []int {
	set := map[int]bool{}
	for _, port := range c.Ports {
		set[port] = true
	}
	for _, svc := range c.Services {
		if svc.Port != 0 {
			set[svc.Port] = true
		}
	}
	ports := make([]int, 0, len(set))
	for port := range set {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	return ports
}

// Service looks a service up by name.
func (c *Config) Service(name string) (Service, bool) {
	for _, svc := range c.Services {
		if svc.Name == name {
			return svc, true
		}
	}
	return Service{}, false
}

// SessionName is the tmux session the services run in on the space.
func (c *Config) SessionName() string { return "space-" + c.Name }

func validPort(port int) bool { return port >= 1 && port <= 65535 }

// relative accepts a path that stays inside the project root.
func relative(path string) bool {
	if path == "" || filepath.IsAbs(path) || strings.HasPrefix(path, "~") {
		return false
	}
	clean := filepath.Clean(path)
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}
