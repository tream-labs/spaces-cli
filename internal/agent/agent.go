// Package agent is the half of `space` that runs on the space itself. The laptop copies this same
// binary over and calls `space agent ...` through SSH; results come back as JSON on stdout, and
// anything a person should read goes to stderr.
package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tream-labs/spaces-cli/internal/config"
)

// Project is a space.yaml as the space remembers it, with its folder resolved.
type Project struct {
	Config    config.Config `json:"config"`
	RemoteDir string        `json:"remote_dir"`
}

// UpResult says what `agent up` did to each service.
type UpResult struct {
	Services []ServiceAction `json:"services"`
}

type ServiceAction struct {
	Name   string `json:"name"`
	Action string `json:"action"` // started, restarted, unchanged, removed
}

// Status is the state of one project on the space.
type Status struct {
	Project  string          `json:"project"`
	Known    bool            `json:"known"`
	Services []ServiceStatus `json:"services"`
}

type ServiceStatus struct {
	Name  string `json:"name"`
	Port  int    `json:"port,omitempty"`
	State string `json:"state"` // ready, starting, running, stopped, exited (N), ...
	Ready bool   `json:"ready"`
}

// Main runs one agent command and returns the process exit code.
func Main(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: space agent <resolve|up|down|status|restart|run> ...")
		return 2
	}
	var result any
	var err error
	switch command, rest := args[0], args[1:]; {
	case command == "resolve" && len(rest) == 1:
		result, err = resolve(rest[0])
	case command == "up" && len(rest) == 0:
		result, err = up(os.Stdin)
	case command == "down" && len(rest) == 1:
		err = down(rest[0])
	case command == "status" && len(rest) == 1:
		result, err = status(rest[0])
	case command == "restart" && len(rest) == 2:
		err = restart(rest[0], rest[1])
	case command == "run" && len(rest) == 2:
		return runService(rest[0], rest[1])
	default:
		fmt.Fprintf(os.Stderr, "space agent: unknown command or wrong arguments: %s\n", strings.Join(args, " "))
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if result != nil {
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	}
	return 0
}

func logf(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }

func home() string {
	dir, err := os.UserHomeDir()
	if err != nil {
		return "/"
	}
	return dir
}

func projectFile(name string) string {
	return filepath.Join(home(), ".space", "projects", name+".json")
}

func stateFile(project, service string) string {
	return filepath.Join(home(), ".space", "run", project, service+".state")
}

func expand(path string) string {
	if path == "~" {
		return home()
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home(), path[2:])
	}
	return path
}

// resolve creates the project folder if needed and returns its absolute path, which is what the
// file sync needs as its far end.
func resolve(path string) (map[string]string, error) {
	abs, err := filepath.Abs(expand(path))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return map[string]string{"path": abs}, nil
}

func loadProject(name string) (*Project, error) {
	data, err := os.ReadFile(projectFile(name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("project %q has not been brought up on this space (run `space up`)", name)
		}
		return nil, err
	}
	var proj Project
	if err := json.Unmarshal(data, &proj); err != nil {
		return nil, fmt.Errorf("%s: %w", projectFile(name), err)
	}
	return &proj, nil
}

func saveProject(proj *Project) error {
	path := projectFile(proj.Config.Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(proj, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// up brings the space in line with the config read from input: Docker running, each compose
// stack up, one tmux window per service. Running it again changes only what differs, so it is
// also how an edited space.yaml is applied.
func up(input io.Reader) (*UpResult, error) {
	var cfg config.Config
	if err := json.NewDecoder(input).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	resolved, err := resolve(cfg.RemoteDir)
	if err != nil {
		return nil, err
	}
	proj := &Project{Config: cfg, RemoteDir: resolved["path"]}

	var previous *Project
	if old, err := loadProject(cfg.Name); err == nil {
		previous = old
	}

	if len(cfg.Docker) > 0 {
		if err := ensureDocker(); err != nil {
			return nil, err
		}
		for _, compose := range cfg.Docker {
			if err := composeUp(compose, proj.RemoteDir); err != nil {
				return nil, err
			}
		}
	}

	if err := saveProject(proj); err != nil {
		return nil, err
	}
	if len(cfg.Services) > 0 {
		if _, err := exec.LookPath("tmux"); err != nil {
			return nil, errors.New("tmux is not installed on this space")
		}
	}

	session := cfg.SessionName()
	existing, err := windows(session)
	if err != nil {
		return nil, err
	}
	result := &UpResult{}
	wanted := map[string]bool{}
	for _, svc := range cfg.Services {
		wanted[svc.Name] = true
		id, running := existing[svc.Name]
		action := "unchanged"
		switch {
		case !running:
			if err := createWindow(session, cfg.Name, svc.Name); err != nil {
				return nil, fmt.Errorf("starting %s: %w", svc.Name, err)
			}
			action = "started"
		case changed(previous, proj, svc.Name):
			if err := respawnWindow(id, cfg.Name, svc.Name); err != nil {
				return nil, fmt.Errorf("restarting %s: %w", svc.Name, err)
			}
			action = "restarted"
		}
		result.Services = append(result.Services, ServiceAction{svc.Name, action})
	}
	// A service taken out of space.yaml should not keep running.
	for name, id := range existing {
		if !wanted[name] {
			if _, err := tmux("kill-window", "-t", id); err == nil {
				result.Services = append(result.Services, ServiceAction{name, "removed"})
			}
		}
	}
	return result, nil
}

// changed reports whether a service's definition differs from what its window was started with.
func changed(previous, current *Project, service string) bool {
	if previous == nil || previous.RemoteDir != current.RemoteDir {
		return true
	}
	before, ok := previous.Config.Service(service)
	if !ok {
		return true
	}
	after, _ := current.Config.Service(service)
	a, _ := json.Marshal(before)
	b, _ := json.Marshal(after)
	return string(a) != string(b)
}

// down stops every service of a project. Docker containers are left alone: they hold data, and
// stopping the machine stops them anyway.
func down(name string) error {
	proj, err := loadProject(name)
	if err != nil {
		return nil // never brought up: nothing to stop
	}
	session := proj.Config.SessionName()
	if hasSession(session) {
		if _, err := tmux("kill-session", "-t", "="+session); err != nil {
			return err
		}
	}
	// Each window's runner stops its service when the window closes. Make sure of it.
	for _, svc := range proj.Config.Services {
		if svc.Port == 0 {
			continue
		}
		if stopped, err := freePort(svc.Port, portPatience+stopGrace); err != nil {
			logf("%s: %v", svc.Name, err)
		} else if stopped != "" {
			logf("%s: stopped %s, which was still holding port %d", svc.Name, stopped, svc.Port)
		}
		_ = os.Remove(stateFile(name, svc.Name))
	}
	return nil
}

func restart(project, service string) error {
	proj, err := loadProject(project)
	if err != nil {
		return err
	}
	if _, ok := proj.Config.Service(service); !ok {
		return fmt.Errorf("no service %q in project %s", service, project)
	}
	session := proj.Config.SessionName()
	existing, err := windows(session)
	if err != nil {
		return err
	}
	if id, ok := existing[service]; ok {
		return respawnWindow(id, project, service)
	}
	return createWindow(session, project, service)
}

func status(name string) (*Status, error) {
	result := &Status{Project: name}
	proj, err := loadProject(name)
	if err != nil {
		return result, nil
	}
	result.Known = true
	existing, err := windows(proj.Config.SessionName())
	if err != nil {
		return nil, err
	}
	for _, svc := range proj.Config.Services {
		_, window := existing[svc.Name]
		state := serviceState(name, svc, window)
		result.Services = append(result.Services, ServiceStatus{
			Name: svc.Name, Port: svc.Port, State: state, Ready: state == "ready" || state == "running",
		})
	}
	return result, nil
}

// serviceState turns what the runner last recorded, plus whether the port answers, into one word.
func serviceState(project string, svc config.Service, window bool) string {
	if !window {
		return "stopped"
	}
	recorded := "starting"
	if data, err := os.ReadFile(stateFile(project, svc.Name)); err == nil {
		recorded = strings.TrimSpace(string(data))
	}
	switch {
	case strings.HasPrefix(recorded, "exited "):
		return "exited (" + strings.TrimPrefix(recorded, "exited ") + ")"
	case recorded != "running":
		return recorded
	case svc.Port == 0:
		return "running"
	case Listening(svc.Port):
		return "ready"
	default:
		return "starting"
	}
}

// ensureDocker starts the Docker daemon if it is not answering.
func ensureDocker() error {
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("docker is not installed on this space")
	}
	if exec.Command("docker", "info").Run() == nil {
		return nil
	}
	logf("Starting Docker")
	if out, err := exec.Command("sudo", "-n", "systemctl", "start", "docker").CombinedOutput(); err != nil {
		return fmt.Errorf("could not start Docker: %s", strings.TrimSpace(string(out)))
	}
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		if exec.Command("docker", "info").Run() == nil {
			return nil
		}
	}
	return errors.New("Docker was started but is not answering")
}

func composeUp(compose config.Compose, remoteDir string) error {
	dir := filepath.Join(remoteDir, compose.Dir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("docker: %s does not exist on this space (has the sync finished?)", dir)
	}
	args := []string{"compose"}
	for _, profile := range compose.Profiles {
		args = append(args, "--profile", profile)
	}
	args = append(args, "up", "-d", "--wait")
	if compose.Build {
		args = append(args, "--build")
	}
	cmd := exec.Command("docker", args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr // stdout is reserved for the JSON result
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker compose up in %s: %w", compose.Dir, err)
	}
	return nil
}
