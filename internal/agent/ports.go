package agent

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Listening reports whether something accepts connections on a local port.
func Listening(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 300*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

var ssPidRe = regexp.MustCompile(`pid=(\d+)`)

// listenerPIDs finds the processes listening on a port. Only this user's processes are visible,
// which is the right limit: a root-owned listener (a Docker port mapping) is not ours to stop.
func listenerPIDs(port int) []int {
	var out []byte
	var pids []int
	seen := map[int]bool{}
	add := func(text string) {
		if pid, err := strconv.Atoi(text); err == nil && pid > 1 && pid != os.Getpid() && !seen[pid] {
			seen[pid] = true
			pids = append(pids, pid)
		}
	}
	if runtime.GOOS == "linux" {
		ss := "ss"
		if _, err := exec.LookPath(ss); err != nil {
			ss = "/usr/sbin/ss"
		}
		out, _ = exec.Command(ss, "-Hltnp", fmt.Sprintf("sport = :%d", port)).Output()
		for _, match := range ssPidRe.FindAllStringSubmatch(string(out), -1) {
			add(match[1])
		}
		return pids
	}
	out, _ = exec.Command("lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-t").Output()
	for _, line := range strings.Fields(string(out)) {
		add(line)
	}
	return pids
}

func waitUntilFree(port int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for Listening(port) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
	return true
}

// freePort makes sure nothing is left listening on a port a service owns: it waits for whatever is
// there to finish shutting down, then stops it. Returns a description of anything it had to stop.
func freePort(port int, patience time.Duration) (stopped string, err error) {
	if port == 0 || waitUntilFree(port, patience) {
		return "", nil
	}
	pids := listenerPIDs(port)
	if len(pids) == 0 {
		return "", fmt.Errorf("port %d is in use by a process this user cannot see or stop", port)
	}
	names := make([]string, 0, len(pids))
	for _, pid := range pids {
		names = append(names, fmt.Sprintf("pid %d", pid))
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	stopped = strings.Join(names, ", ")
	if waitUntilFree(port, 8*time.Second) {
		return stopped, nil
	}
	for _, pid := range listenerPIDs(port) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if !waitUntilFree(port, 5*time.Second) {
		return stopped, fmt.Errorf("port %d is still in use after stopping %s", port, stopped)
	}
	return stopped, nil
}
