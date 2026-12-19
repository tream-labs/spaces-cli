package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tream-labs/spaces-cli/internal/agentbin"
)

// sshConn is one shared SSH connection to a space. Opening a connection through AWS Systems
// Manager takes seconds, so one is opened in the background and every command and port forward
// rides on it.
type sshConn struct {
	host string
	sock string
	// temporary marks a background connection opened for one command, to be closed after it.
	temporary bool
}

func stateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".space")
}

func newSSH(host string) (*sshConn, error) {
	dir := filepath.Join(stateDir(), "ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &sshConn{host: host, sock: filepath.Join(dir, host+".sock")}, nil
}

var masterPidRe = regexp.MustCompile(`pid=(\d+)`)

// masterPID is the process id of the background connection, or 0 when there is none.
func (s *sshConn) masterPID() int {
	out, err := exec.Command("ssh", "-S", s.sock, "-O", "check", s.host).CombinedOutput()
	if err != nil {
		return 0
	}
	if match := masterPidRe.FindSubmatch(out); match != nil {
		pid, _ := strconv.Atoi(string(match[1]))
		return pid
	}
	return 0
}

// connect makes sure a background connection is up.
//
// With keep, it is one that stays until `space down`: it carries the port forwards. Without, it
// is one that ends by itself half a minute after its last use, so a command that is interrupted
// cannot leave a connection behind that keeps the space from going idle.
func (s *sshConn) connect(keep bool) error {
	if s.masterPID() != 0 {
		permanent := s.forwards().Permanent
		if permanent || !keep {
			s.temporary = !permanent
			return nil
		}
		s.disconnect() // a short-lived connection is up, and a lasting one is wanted
	}
	_ = os.Remove(s.sock)
	// A backgrounded ssh keeps its output open, so collect errors in a file: a pipe would never
	// reach end-of-file.
	logFile, err := os.CreateTemp("", "space-ssh-*.log")
	if err != nil {
		return err
	}
	defer os.Remove(logFile.Name())
	defer logFile.Close()

	common := []string{
		"-S", s.sock,
		"-o", "BatchMode=yes",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=4",
		"-o", "ConnectTimeout=40",
	}
	var args []string
	if keep {
		args = append([]string{"-M", "-f", "-N", "-o", "ControlPersist=yes"}, common...)
		args = append(args, s.host)
	} else {
		args = append([]string{"-o", "ControlMaster=auto", "-o", "ControlPersist=30"}, common...)
		args = append(args, s.host, "true")
	}
	cmd := exec.Command("ssh", args...)
	cmd.Stderr = logFile
	if err := cmd.Run(); err != nil {
		text, _ := os.ReadFile(logFile.Name())
		return fmt.Errorf("could not connect to %s:\n%s", s.host, indent(strings.TrimSpace(string(text))))
	}
	s.temporary = !keep
	if keep {
		s.saveForwards(forwardState{MasterPID: s.masterPID(), Permanent: true})
	}
	return nil
}

// connectWithRetry is for a machine that has only just started and may not accept SSH yet.
func (s *sshConn) connectWithRetry(keep bool, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		err := s.connect(keep)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(5 * time.Second)
	}
}

// close ends the background connection if it was opened only for the current command.
func (s *sshConn) close() {
	if s.temporary {
		s.disconnect()
	}
}

func (s *sshConn) disconnect() {
	_ = exec.Command("ssh", "-S", s.sock, "-O", "exit", s.host).Run()
	_ = os.Remove(s.sock)
}

// run executes a command on the space and returns what it printed. Its error output is shown
// as it arrives, because that is where the agent reports progress.
func (s *sshConn) run(stdin []byte, command string) ([]byte, error) {
	cmd := exec.Command("ssh", "-S", s.sock, "-o", "BatchMode=yes", s.host, "--", command)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &indenter{}
	err := cmd.Run()
	return out.Bytes(), err
}

// interactive hands the terminal to a command on the space.
func (s *sshConn) interactive(command string) error {
	cmd := exec.Command("ssh", "-S", s.sock, "-t", s.host, "--", command)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

const agentPath = "~/.space/space"

// agent runs `space agent ...` on the space and decodes its JSON reply into result (if not nil).
func (s *sshConn) agent(stdin []byte, result any, args ...string) error {
	command := agentPath + " agent"
	for _, arg := range args {
		command += " " + shellQuote(arg)
	}
	out, err := s.run(stdin, command)
	if err != nil {
		return fmt.Errorf("on the space, `space agent %s` failed", strings.Join(args, " "))
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(out, result); err != nil {
		return fmt.Errorf("unexpected reply from the space: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// installAgent copies the Linux build of this program to the space, unless the same build is
// already there. Reports whether it had to.
func (s *sshConn) installAgent() (bool, error) {
	binary, err := agentbin.Gzipped()
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256(binary)
	want := hex.EncodeToString(sum[:])

	out, err := s.run(nil, "mkdir -p ~/.space && uname -sm && cat ~/.space/agent.sha256 2>/dev/null; true")
	if err != nil {
		return false, errors.New("could not run commands on the space")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if platform := strings.TrimSpace(lines[0]); platform != "Linux x86_64" {
		return false, fmt.Errorf("the space is %q; this version of space only supports Linux x86_64 spaces", platform)
	}
	if len(lines) > 1 && strings.TrimSpace(lines[1]) == want {
		return false, nil
	}
	install := "gunzip -c > ~/.space/space.new && chmod 755 ~/.space/space.new && " +
		"mv ~/.space/space.new ~/.space/space && echo " + want + " > ~/.space/agent.sha256"
	if _, err := s.run(binary, install); err != nil {
		return false, errors.New("could not copy the agent to the space")
	}
	return true, nil
}

func forwardSpec(port int) string { return fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", port, port) }

func (s *sshConn) forward(port int) error {
	out, err := exec.Command("ssh", "-S", s.sock, "-O", "forward", "-L", forwardSpec(port), s.host).CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *sshConn) cancelForward(port int) {
	_ = exec.Command("ssh", "-S", s.sock, "-O", "cancel", "-L", forwardSpec(port), s.host).Run()
}

// forwardState remembers which ports ride on which background connection. A forward dies with
// its connection, so a record made under a different connection means nothing.
type forwardState struct {
	MasterPID int `json:"master_pid"`
	// Permanent is true for the connection `space up` opened, which lasts until `space down`.
	Permanent bool  `json:"permanent"`
	Ports     []int `json:"ports"`
}

func (s *sshConn) stateFile() string { return filepath.Join(stateDir(), "ssh", s.host+".json") }

func (s *sshConn) forwards() forwardState {
	var state forwardState
	if data, err := os.ReadFile(s.stateFile()); err == nil {
		_ = json.Unmarshal(data, &state)
	}
	if pid := s.masterPID(); pid == 0 || state.MasterPID != pid {
		return forwardState{MasterPID: pid}
	}
	return state
}

func (s *sshConn) saveForwards(state forwardState) {
	if data, err := json.Marshal(state); err == nil {
		_ = os.WriteFile(s.stateFile(), data, 0o600)
	}
}

// ensureForwards makes exactly the wanted ports answer on localhost. Ports that something else
// on this machine already holds are returned as busy rather than failing everything.
func (s *sshConn) ensureForwards(wanted []int) (active []int, busy []int) {
	state := s.forwards()
	have := map[int]bool{}
	for _, port := range state.Ports {
		have[port] = true
	}
	want := map[int]bool{}
	for _, port := range wanted {
		want[port] = true
		if have[port] {
			active = append(active, port)
			continue
		}
		if !localPortFree(port) || s.forward(port) != nil {
			busy = append(busy, port)
			continue
		}
		active = append(active, port)
	}
	for _, port := range state.Ports {
		if !want[port] {
			s.cancelForward(port)
		}
	}
	state.Ports = active
	s.saveForwards(state)
	return active, busy
}

func localPortFree(port int) bool {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	listener.Close()
	return true
}

// indenter prints remote progress output indented under the step that caused it.
type indenter struct{ midLine bool }

func (w *indenter) Write(data []byte) (int, error) {
	for _, b := range data {
		if !w.midLine {
			os.Stderr.WriteString("    ")
			w.midLine = true
		}
		os.Stderr.Write([]byte{b})
		if b == '\n' {
			w.midLine = false
		}
	}
	return len(data), nil
}

func indent(text string) string {
	return "    " + strings.ReplaceAll(text, "\n", "\n    ")
}
