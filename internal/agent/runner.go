package agent

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/tream-labs/spaces-cli/internal/config"
)

// runner keeps one service going inside its tmux window: it starts the command, restarts it when
// a watched file changes or Enter is pressed, and makes sure a stop really stops it.
type runner struct {
	project string
	svc     config.Service
	dir     string
}

const (
	stopGrace = 10 * time.Second
	// How long something found on a service's port at start gets to finish shutting down by
	// itself (a previous runner may still be stopping it) before it is stopped.
	portPatience = 15 * time.Second
	// The same, right after this runner stopped its own service: by then only a server that was
	// started outside the service's process group can be left, so there is less to wait for.
	strayPatience = 3 * time.Second
	watchEvery    = time.Second
)

// runService is `space agent run <project> <service>`: what each tmux window executes.
func runService(project, service string) int {
	proj, err := loadProject(project)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	svc, ok := proj.Config.Service(service)
	if !ok {
		fmt.Fprintf(os.Stderr, "no service %q in project %s\n", service, project)
		return 1
	}
	r := &runner{project: project, svc: svc, dir: filepath.Join(proj.RemoteDir, svc.Dir)}
	return r.loop()
}

func (r *runner) say(format string, args ...any) {
	fmt.Printf("\033[36m[space]\033[0m "+format+"\n", args...)
}

func (r *runner) loop() int {
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	keys := make(chan struct{}, 1)
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			select {
			case keys <- struct{}{}:
			default:
			}
		}
	}()

	var changes chan string
	if len(r.svc.Reload) > 0 {
		roots := make([]string, 0, len(r.svc.Reload))
		for _, path := range r.svc.Reload {
			roots = append(roots, filepath.Join(r.dir, path))
		}
		changes = make(chan string, 1)
		go watch(roots, watchEvery, changes, nil)
	}
	idleHint := "Press Enter to start it again."
	if changes != nil {
		idleHint = "It starts again when a watched file changes, or press Enter."
	}

	withBefore := true
	for {
		cmd, done, err := r.start(withBefore)
		running := err == nil
		if err != nil {
			r.setState("exited 1")
			r.say("could not start: %v. %s", err, idleHint)
		}

	wait:
		for {
			select {
			case code := <-done:
				running, done = false, nil
				r.setState(fmt.Sprintf("exited %d", code))
				r.say("exited with code %d. %s", code, idleHint)

			case what := <-changes:
				r.say("changed: %s", what)
				if running {
					r.stop(cmd, done)
				}
				withBefore = false
				break wait

			case <-keys:
				if running {
					r.stop(cmd, done)
				}
				withBefore = true
				break wait

			case sig := <-signals:
				if sig == syscall.SIGINT && running {
					r.stop(cmd, done)
					running, done = false, nil
					r.setState("stopped")
					r.say("stopped. Press Enter to start it again, or Ctrl-C again to close this window.")
					continue
				}
				if running {
					r.stop(cmd, done)
				}
				r.setState("stopped")
				return 0
			}
		}
	}
}

// start launches the service in its own process group, so everything it spawns can be stopped
// together. Its output goes straight to the window.
func (r *runner) start(withBefore bool) (*exec.Cmd, chan int, error) {
	if r.svc.Port != 0 && Listening(r.svc.Port) {
		r.say("port %d is in use; waiting for it to free up", r.svc.Port)
		stopped, err := freePort(r.svc.Port, portPatience)
		if err != nil {
			return nil, nil, err
		}
		if stopped != "" {
			r.say("stopped %s, which was holding port %d", stopped, r.svc.Port)
		}
	}
	if info, err := os.Stat(r.dir); err != nil || !info.IsDir() {
		return nil, nil, fmt.Errorf("%s does not exist on this space (has the sync finished?)", r.dir)
	}

	// A background process group that touches terminal settings is normally suspended (SIGTTOU).
	// Ignoring the signal, which children inherit, lets such tools carry on.
	script := "trap '' TTOU TTIN; "
	if withBefore && r.svc.Before != "" {
		r.say("%s", r.svc.Before)
		script += r.svc.Before + " && "
	}
	script += r.svc.Run

	cmd := exec.Command("bash", "-lc", script) // login shell: picks up JAVA_HOME, PATH and friends
	cmd.Dir = r.dir
	cmd.Env = os.Environ()
	names := make([]string, 0, len(r.svc.Env))
	for name := range r.svc.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cmd.Env = append(cmd.Env, name+"="+r.svc.Env[name])
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr // stdin stays /dev/null: the window's keys are ours
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	r.say("%s", r.svc.Run)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	r.setState("running")
	done := make(chan int, 1)
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			code = 1
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			}
		}
		done <- code
	}()
	return cmd, done, nil
}

// stop ends the service and everything it started, politely first.
func (r *runner) stop(cmd *exec.Cmd, done chan int) {
	r.setState("stopping")
	group := -cmd.Process.Pid
	_ = syscall.Kill(group, syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(stopGrace):
		r.say("still running after %s; killing it", stopGrace)
		_ = syscall.Kill(group, syscall.SIGKILL)
		<-done
	}
	// A build tool may run the real server as the child of a daemon, outside the group just
	// stopped. The port is the proof that it has gone.
	if stopped, err := freePort(r.svc.Port, strayPatience); err != nil {
		r.say("%v", err)
	} else if stopped != "" {
		r.say("stopped %s, which was still holding port %d", stopped, r.svc.Port)
	}
}

func (r *runner) setState(state string) {
	path := stateFile(r.project, r.svc.Name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte(state+"\n"), 0o644)
}
