package agent

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func tmux(args ...string) (string, error) {
	out, err := exec.Command("tmux", args...).CombinedOutput()
	text := strings.TrimRight(string(out), "\n")
	if err != nil {
		return text, fmt.Errorf("tmux %s: %s", args[0], text)
	}
	return text, nil
}

// The "=" prefix makes tmux match the session name exactly rather than by prefix.
func hasSession(session string) bool {
	return exec.Command("tmux", "has-session", "-t", "="+session).Run() == nil
}

// windows maps each window's name to its id (@N) in a session. No session means no windows.
func windows(session string) (map[string]string, error) {
	found := map[string]string{}
	if !hasSession(session) {
		return found, nil
	}
	out, err := tmux("list-windows", "-t", "="+session, "-F", "#{window_id}\t#{window_name}")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(out, "\n") {
		if id, name, ok := strings.Cut(line, "\t"); ok {
			found[name] = id
		}
	}
	return found, nil
}

// runnerCommand is what a service's window executes: this same binary, as the service's runner.
// Project and service names are restricted to [a-z0-9_-], so they need no quoting.
func runnerCommand(project, service string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("'%s' agent run %s %s", strings.ReplaceAll(self, "'", `'\''`), project, service), nil
}

func createWindow(session, project, service string) error {
	command, err := runnerCommand(project, service)
	if err != nil {
		return err
	}
	var id string
	if hasSession(session) {
		id, err = tmux("new-window", "-d", "-P", "-F", "#{window_id}", "-t", "="+session+":", "-n", service, command)
	} else {
		id, err = tmux("new-session", "-d", "-P", "-F", "#{window_id}", "-s", session, "-n", service, "-x", "200", "-y", "50", command)
	}
	if err != nil {
		return err
	}
	// Windows are found by name, so a program must not be able to rename one.
	for _, option := range []string{"automatic-rename", "allow-rename"} {
		_, _ = tmux("set-option", "-w", "-t", id, option, "off")
	}
	return nil
}

// respawnWindow replaces whatever runs in a window. The old runner is hung up on, and stops its
// service on the way out; the new one waits for the port before starting.
func respawnWindow(id, project, service string) error {
	command, err := runnerCommand(project, service)
	if err != nil {
		return err
	}
	_, err = tmux("respawn-window", "-k", "-t", id, command)
	return err
}
