package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tream-labs/spaces-cli/internal/config"
)

// mutagenSession is the part of `mutagen sync list` output this program reads.
type mutagenSession struct {
	Identifier string          `json:"identifier"`
	Name       string          `json:"name"`
	Alpha      mutagenEndpoint `json:"alpha"`
	Beta       mutagenEndpoint `json:"beta"`
	Ignore     struct {
		Paths []string `json:"paths"`
	} `json:"ignore"`
	Paused           bool              `json:"paused"`
	Status           string            `json:"status"`
	LastError        string            `json:"lastError"`
	SuccessfulCycles int               `json:"successfulCycles"`
	Conflicts        []json.RawMessage `json:"conflicts"`
}

type mutagenEndpoint struct {
	Protocol        string `json:"protocol"`
	Host            string `json:"host"`
	Path            string `json:"path"`
	StagingProgress *struct {
		ReceivedFiles uint64 `json:"receivedFiles"`
		ExpectedFiles uint64 `json:"expectedFiles"`
	} `json:"stagingProgress"`
}

func mutagen(args ...string) (string, error) {
	out, err := exec.Command("mutagen", args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("mutagen %s: %s", strings.Join(args[:min(2, len(args))], " "), text)
	}
	return text, nil
}

func mutagenSessions() ([]mutagenSession, error) {
	if _, err := exec.LookPath("mutagen"); err != nil {
		return nil, errors.New("Mutagen is not installed (brew install mutagen-io/mutagen/mutagen), or set `sync: {enabled: false}`")
	}
	out, err := exec.Command("mutagen", "sync", "list", "--template", "{{ json . }}").Output()
	if err != nil {
		return nil, fmt.Errorf("mutagen sync list: %w", err)
	}
	var sessions []mutagenSession
	if err := json.Unmarshal(out, &sessions); err != nil {
		return nil, fmt.Errorf("reading mutagen's session list: %w", err)
	}
	return sessions, nil
}

func syncName(cfg *config.Config) string {
	return "space-" + strings.ReplaceAll(cfg.Name, "_", "-")
}

// findSync picks the session that already links this folder to this space, whoever created it.
func findSync(sessions []mutagenSession, localDir, host, remoteDir string) *mutagenSession {
	local := localDir
	if real, err := filepath.EvalSymlinks(localDir); err == nil {
		local = real
	}
	for i, session := range sessions {
		alpha, beta := session.Alpha, session.Beta
		if (alpha.Path == localDir || alpha.Path == local) && beta.Host == host &&
			filepath.Clean(beta.Path) == filepath.Clean(remoteDir) {
			return &sessions[i]
		}
	}
	return nil
}

func sameIgnores(a, b []string) bool {
	x, y := append([]string{}, a...), append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, "\n") == strings.Join(y, "\n")
}

// ensureSync makes sure a two-way sync between the project folder and the space exists and is
// running, then waits until both sides match.
func ensureSync(cfg *config.Config, remoteDir string) error {
	sessions, err := mutagenSessions()
	if err != nil {
		return err
	}
	session := findSync(sessions, cfg.LocalDir, cfg.Host, remoteDir)
	ours := syncName(cfg)

	if session != nil && session.Name == ours && !sameIgnores(session.Ignore.Paths, cfg.Sync.Ignore) {
		note("sync: the ignore list changed, so the sync is being recreated")
		if _, err := mutagen("sync", "terminate", session.Identifier); err != nil {
			return err
		}
		session = nil
	}
	if session == nil {
		args := []string{"sync", "create", "--name", ours}
		for _, pattern := range cfg.Sync.Ignore {
			args = append(args, "--ignore", pattern)
		}
		args = append(args, cfg.LocalDir, cfg.Host+":"+remoteDir)
		if _, err := mutagen(args...); err != nil {
			return err
		}
		note("sync: created (%s)", ours)
	} else {
		if session.Name != ours && !sameIgnores(session.Ignore.Paths, cfg.Sync.Ignore) {
			note("sync: using your existing Mutagen session %q; its ignore list is its own, not space.yaml's", session.Name)
		}
		if session.Paused {
			if _, err := mutagen("sync", "resume", session.Identifier); err != nil {
				return err
			}
		}
	}
	return waitForSync(cfg, remoteDir)
}

// waitForSync blocks until the two sides have matched at least once and nothing is in flight.
func waitForSync(cfg *config.Config, remoteDir string) error {
	last, since := "", time.Now()
	for {
		sessions, err := mutagenSessions()
		if err != nil {
			return err
		}
		session := findSync(sessions, cfg.LocalDir, cfg.Host, remoteDir)
		if session == nil {
			return errors.New("the sync session disappeared")
		}
		if session.Status == "watching" && session.SuccessfulCycles > 0 {
			name := session.Name
			if len(session.Conflicts) > 0 {
				warn("sync: up to date, but %d conflict(s) need attention (mutagen sync list %s)", len(session.Conflicts), name)
			} else {
				done("sync: up to date")
			}
			return nil
		}
		if strings.HasPrefix(session.Status, "halted") {
			return fmt.Errorf("the sync has halted (%s). Check `mutagen sync list %s`, then `mutagen sync reset %s`",
				session.Status, session.Name, session.Name)
		}
		line := strings.ReplaceAll(session.Status, "-", " ")
		for _, end := range []mutagenEndpoint{session.Alpha, session.Beta} {
			if p := end.StagingProgress; p != nil && p.ExpectedFiles > 0 {
				line += fmt.Sprintf(" (%d of %d files)", p.ReceivedFiles, p.ExpectedFiles)
			}
		}
		if session.LastError != "" && session.Status == "disconnected" {
			line += ": " + session.LastError
		}
		if line != last || time.Since(since) > 20*time.Second {
			note("sync: %s", line)
			last, since = line, time.Now()
		}
		time.Sleep(2 * time.Second)
	}
}

// pauseSync stops the sync retrying against a space that is going away.
func pauseSync(cfg *config.Config, remoteDir string) {
	sessions, err := mutagenSessions()
	if err != nil {
		return
	}
	var session *mutagenSession
	if remoteDir != "" {
		session = findSync(sessions, cfg.LocalDir, cfg.Host, remoteDir)
	} else {
		for i := range sessions {
			if sessions[i].Alpha.Path == cfg.LocalDir && sessions[i].Beta.Host == cfg.Host {
				session = &sessions[i]
			}
		}
	}
	if session == nil || session.Paused {
		return
	}
	if _, err := mutagen("sync", "pause", session.Identifier); err == nil {
		done("sync paused")
	}
}
