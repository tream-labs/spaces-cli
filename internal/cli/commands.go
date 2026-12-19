// Package cli is the half of `space` that runs on a laptop.
package cli

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tream-labs/spaces-cli/internal/agent"
	"github.com/tream-labs/spaces-cli/internal/config"
	"github.com/tream-labs/spaces-cli/internal/selfupdate"
)

//go:embed space.example.yaml
var exampleConfig []byte

const usage = `space: run a project's dev environment on a Tream space, driven from your laptop.

Usage: space <command> [flags]

  up        Start the space if needed, sync the project, forward its ports and start its services
  status    Show the machine, the sync, the forwarded ports and each service
  logs      Open the services' windows on the space (tmux). Add a service name to land on it
  restart   Restart one service
  ssh       Open a shell on the space in the project folder
  down      Stop the services, close the port forwards and pause the sync (--stop also stops the machine)
  init      Write a starter space.yaml in this folder
  update    Replace this program with the latest release
  version   Print the version

Every command reads space.yaml from this folder or the nearest parent; -f names another file.
`

// Main runs one command and returns the process exit code.
func Main(args []string, version string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return 0
	}
	command, rest := args[0], args[1:]
	var err error
	switch command {
	case "agent":
		return agent.Main(rest)
	case "up":
		err = cmdUp(rest)
	case "status":
		err = cmdStatus(rest)
	case "logs", "attach":
		err = cmdLogs(rest)
	case "restart":
		err = cmdRestart(rest)
	case "ssh":
		err = cmdSSH(rest)
	case "down":
		err = cmdDown(rest)
	case "init":
		err = cmdInit()
	case "update":
		err = cmdUpdate(version)
	case "version", "--version", "-v":
		fmt.Println(version)
	default:
		fmt.Fprintf(os.Stderr, "space: unknown command %q\n\n%s", command, usage)
		return 2
	}
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, paint("31", "error:"), err)
		}
		return 1
	}
	return 0
}

func flags(name string) (*flag.FlagSet, *string) {
	set := flag.NewFlagSet("space "+name, flag.ContinueOnError)
	file := set.String("f", "", "path to space.yaml (default: nearest one at or above this folder)")
	return set, file
}

func load(file string) (*config.Config, error) {
	if file == "" {
		found, err := config.Find(".")
		if err != nil {
			return nil, err
		}
		file = found
	}
	return config.Load(file)
}

const noSSHConfigHelp = `%s is not in your SSH config.
Open the space in Tream Spaces, copy its SSH config block into ~/.ssh/config, then run this again.`

// reach makes sure the space is running and connected, starting the machine when it is stopped.
//
// The background connection it opens stays open only when keep is true (`space up`): it carries
// the port forwards, and an open connection is also what stops a space shutting itself down as
// idle. Every other command gets a connection that close() ends, unless `space up` already had
// one open.
func reach(cfg *config.Config, startIfStopped, keep bool) (*sshConn, *machine, error) {
	conn, err := newSSH(cfg.Host)
	if err != nil {
		return nil, nil, err
	}
	m, err := lookupMachine(cfg.Host)
	if errors.Is(err, errNoSSHConfig) {
		return nil, nil, fmt.Errorf(noSSHConfigHelp, cfg.Host)
	}
	if err != nil {
		return nil, nil, err
	}
	if conn.masterPID() != 0 { // already connected, so it is certainly running
		return conn, m, conn.connect(keep)
	}

	justStarted := false
	if m != nil {
		state, err := m.state()
		switch {
		case err != nil:
			warn("could not ask AWS about the machine: %s", firstLine(err.Error()))
			note("%s", m.loginHint())
		case state == "running":
		case !startIfStopped:
			return nil, m, fmt.Errorf("the space is %s (run `space up` to start it)", state)
		case state == "stopped" || state == "stopping" || state == "pending":
			if state == "stopping" {
				note("the space is still stopping; waiting for that to finish")
				if err := m.wait("instance-stopped"); err != nil {
					return nil, m, err
				}
			}
			if state != "pending" {
				if err := m.start(); err != nil {
					return nil, m, fmt.Errorf("could not start the space: %s", firstLine(err.Error()))
				}
			}
			note("starting the space (about a minute)")
			if err := m.wait("instance-running"); err != nil {
				return nil, m, err
			}
			justStarted = true
		default:
			return nil, m, fmt.Errorf("the space's machine is %s and cannot be started", state)
		}
	}

	if justStarted {
		err = conn.connectWithRetry(keep, 4*time.Minute)
	} else {
		err = conn.connect(keep)
	}
	if err != nil {
		return nil, m, err
	}
	return conn, m, nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return line
}

func cmdUp(args []string) error {
	set, file := flags("up")
	wait := set.Duration("wait", 5*time.Minute, "how long to wait for services to be ready (0 = do not wait)")
	if err := set.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*file)
	if err != nil {
		return err
	}
	heading("%s on %s", cfg.Name, cfg.Host)

	conn, _, err := reach(cfg, true, true)
	if err != nil {
		return err
	}
	done("connected")

	if installed, err := conn.installAgent(); err != nil {
		return err
	} else if installed {
		note("installed the space agent on the space")
	}

	var resolved struct {
		Path string `json:"path"`
	}
	if err := conn.agent(nil, &resolved, "resolve", cfg.RemoteDir); err != nil {
		return err
	}

	if cfg.Sync.On() {
		if err := ensureSync(cfg, resolved.Path); err != nil {
			return err
		}
	}

	if ports := cfg.ForwardPorts(); len(ports) > 0 {
		active, busy := conn.ensureForwards(ports)
		if len(active) > 0 {
			done("ports on localhost: %s", joinInts(active))
		}
		if len(busy) > 0 {
			warn("not forwarded, already in use on this machine: %s", joinInts(busy))
		}
	}

	payload, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	var result agent.UpResult
	if err := conn.agent(payload, &result, "up"); err != nil {
		return err
	}
	if len(cfg.Docker) > 0 {
		done("docker: up")
	}
	for _, svc := range result.Services {
		if svc.Action != "unchanged" {
			note("%s: %s", svc.Name, svc.Action)
		}
	}

	if len(cfg.Services) == 0 {
		return nil
	}
	if *wait > 0 {
		waitForServices(conn, cfg, *wait)
	}
	fmt.Println()
	fmt.Println("  space logs      watch the services (Ctrl-b d to leave them running)")
	fmt.Println("  space status    see this again")
	return nil
}

// waitForServices reports each service as it becomes ready, and anything that is not by the limit.
func waitForServices(conn *sshConn, cfg *config.Config, limit time.Duration) {
	start := time.Now()
	reported := map[string]bool{}
	var latest agent.Status
	for {
		if err := conn.agent(nil, &latest, "status", cfg.Name); err != nil {
			warn("%v", err)
			return
		}
		pending := 0
		for _, svc := range latest.Services {
			switch {
			case reported[svc.Name]:
			case svc.Ready:
				reported[svc.Name] = true
				done("%s", describeService(svc))
			case strings.HasPrefix(svc.State, "exited") || svc.State == "stopped":
				reported[svc.Name] = true
				warn("%s — see `space logs %s`", describeService(svc), svc.Name)
			default:
				pending++
			}
		}
		if pending == 0 {
			return
		}
		if time.Since(start) > limit {
			for _, svc := range latest.Services {
				if !reported[svc.Name] {
					warn("%s after %s — see `space logs %s`", describeService(svc), limit, svc.Name)
				}
			}
			return
		}
		time.Sleep(3 * time.Second)
	}
}

func describeService(svc agent.ServiceStatus) string {
	if svc.Port != 0 {
		return fmt.Sprintf("%-16s %-12s http://localhost:%d", svc.Name, svc.State, svc.Port)
	}
	return fmt.Sprintf("%-16s %s", svc.Name, svc.State)
}

func cmdStatus(args []string) error {
	set, file := flags("status")
	if err := set.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*file)
	if err != nil {
		return err
	}
	heading("%s on %s", cfg.Name, cfg.Host)

	conn, _, err := reach(cfg, false, false)
	if err != nil {
		warn("%v", err)
		return nil
	}
	defer conn.close()
	done("machine: running")

	if cfg.Sync.On() {
		if sessions, err := mutagenSessions(); err != nil {
			warn("sync: %v", err)
		} else {
			reportSync(cfg, sessions)
		}
	}
	if ports := conn.forwards().Ports; len(ports) > 0 {
		done("ports on localhost: %s", joinInts(ports))
	} else if len(cfg.ForwardPorts()) > 0 {
		warn("no ports forwarded (run `space up`)")
	}

	var status agent.Status
	if err := conn.agent(nil, &status, "status", cfg.Name); err != nil {
		warn("the space agent is not installed yet (run `space up`)")
		return nil
	}
	if !status.Known {
		warn("this project has not been brought up on the space (run `space up`)")
		return nil
	}
	for _, svc := range status.Services {
		if svc.Ready {
			done("%s", describeService(svc))
		} else {
			warn("%s", describeService(svc))
		}
	}
	return nil
}

func reportSync(cfg *config.Config, sessions []mutagenSession) {
	for _, session := range sessions {
		if session.Alpha.Path != cfg.LocalDir || session.Beta.Host != cfg.Host {
			continue
		}
		state := strings.ReplaceAll(session.Status, "-", " ")
		switch {
		case session.Paused:
			warn("sync: paused (run `space up`)")
		case len(session.Conflicts) > 0:
			warn("sync: %s, %d conflict(s) (mutagen sync list %s)", state, len(session.Conflicts), session.Name)
		case session.Status == "watching":
			done("sync: up to date")
		default:
			note("sync: %s", state)
		}
		return
	}
	warn("sync: not set up (run `space up`)")
}

func cmdLogs(args []string) error {
	set, file := flags("logs")
	if err := set.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*file)
	if err != nil {
		return err
	}
	conn, _, err := reach(cfg, false, false)
	if err != nil {
		return err
	}
	defer conn.close()
	session := "=" + cfg.SessionName()
	command := "tmux attach-session -t " + shellQuote(session)
	if set.NArg() > 0 {
		service := set.Arg(0)
		if _, ok := cfg.Service(service); !ok {
			return fmt.Errorf("no service %q in space.yaml", service)
		}
		command = "tmux select-window -t " + shellQuote(session+":"+service) + " ';' attach-session -t " + shellQuote(session)
	}
	if err := conn.interactive(command); err != nil {
		return errors.New("could not open the services' windows (are they running? try `space status`)")
	}
	return nil
}

func cmdRestart(args []string) error {
	set, file := flags("restart")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 1 {
		return errors.New("usage: space restart <service>")
	}
	cfg, err := load(*file)
	if err != nil {
		return err
	}
	service := set.Arg(0)
	if _, ok := cfg.Service(service); !ok {
		return fmt.Errorf("no service %q in space.yaml", service)
	}
	conn, _, err := reach(cfg, false, false)
	if err != nil {
		return err
	}
	defer conn.close()
	if err := conn.agent(nil, nil, "restart", cfg.Name, service); err != nil {
		return err
	}
	done("%s restarted", service)
	return nil
}

func cmdSSH(args []string) error {
	set, file := flags("ssh")
	if err := set.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*file)
	if err != nil {
		return err
	}
	conn, _, err := reach(cfg, true, false)
	if err != nil {
		return err
	}
	defer conn.close()
	// Exit status of an interactive shell is the user's last command, not a failure of ours.
	_ = conn.interactive("cd " + remotePath(cfg.RemoteDir) + " 2>/dev/null; exec bash -l")
	return nil
}

func cmdDown(args []string) error {
	set, file := flags("down")
	stop := set.Bool("stop", false, "also stop the space's machine")
	if err := set.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*file)
	if err != nil {
		return err
	}
	heading("%s on %s", cfg.Name, cfg.Host)

	conn, m, err := reach(cfg, false, false)
	if err != nil {
		note("%v", err)
	} else {
		if err := conn.agent(nil, nil, "down", cfg.Name); err != nil {
			warn("%v", err)
		} else if len(cfg.Services) > 0 {
			done("services stopped")
		}
	}
	if cfg.Sync.On() {
		pauseSync(cfg, "")
	}
	if conn != nil {
		conn.disconnect()
		done("port forwards closed")
	}
	if *stop {
		if m == nil {
			return errors.New("this space's machine cannot be stopped from here; stop it in Tream Spaces")
		}
		if err := m.stop(); err != nil {
			return fmt.Errorf("could not stop the space: %s", firstLine(err.Error()))
		}
		done("the space is stopping")
	}
	return nil
}

func cmdInit() error {
	if _, err := os.Stat("space.yaml"); err == nil {
		return errors.New("space.yaml already exists here")
	}
	if err := os.WriteFile("space.yaml", exampleConfig, 0o644); err != nil {
		return err
	}
	done("wrote space.yaml: set `space:` to your space's name, describe your services, then run `space up`")
	return nil
}

func cmdUpdate(version string) error {
	latest, updated, err := selfupdate.Run(version)
	if err != nil {
		return err
	}
	if updated {
		done("updated to %s", latest)
	} else {
		done("already on the latest version (%s)", latest)
	}
	return nil
}
