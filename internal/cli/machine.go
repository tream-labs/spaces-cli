package cli

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// machine is the EC2 instance behind a space, worked out from the SSH config block that the
// Spaces app generates: the host name is the instance id, and the proxy command names the AWS
// profile and region.
type machine struct {
	id      string
	profile string
	region  string
}

var (
	instanceRe = regexp.MustCompile(`^i-[0-9a-f]{8,}$`)
	profileRe  = regexp.MustCompile(`--profile[= ]([^\s'"]+)`)
	regionRe   = regexp.MustCompile(`--region[= ]([^\s'"]+)`)
)

var errNoSSHConfig = errors.New("no SSH config for this space")

func lookupMachine(host string) (*machine, error) {
	out, err := exec.Command("ssh", "-G", host).Output()
	if err != nil {
		return nil, fmt.Errorf("ssh -G %s: %w", host, err)
	}
	return parseSSHConfig(host, string(out))
}

// parseSSHConfig reads the output of `ssh -G`.
func parseSSHConfig(host, text string) (*machine, error) {
	m := &machine{}
	for _, line := range strings.Split(text, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "hostname":
			m.id = value
		case "proxycommand":
			if match := profileRe.FindStringSubmatch(value); match != nil {
				m.profile = match[1]
			}
			if match := regionRe.FindStringSubmatch(value); match != nil {
				m.region = match[1]
			}
		}
	}
	if m.id == "" || m.id == host {
		return nil, errNoSSHConfig
	}
	if !instanceRe.MatchString(m.id) || m.region == "" {
		return nil, nil // reachable some other way: nothing here knows how to start or stop it
	}
	return m, nil
}

func (m *machine) aws(args ...string) (string, error) {
	if _, err := exec.LookPath("aws"); err != nil {
		return "", errors.New("the AWS CLI is not installed")
	}
	full := append(args, "--region", m.region, "--output", "text")
	if m.profile != "" {
		full = append(full, "--profile", m.profile)
	}
	out, err := exec.Command("aws", full...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return "", errors.New(text)
	}
	return text, nil
}

// state is the EC2 state name: pending, running, stopping, stopped, shutting-down, terminated.
func (m *machine) state() (string, error) {
	return m.aws("ec2", "describe-instances", "--instance-ids", m.id,
		"--query", "Reservations[0].Instances[0].State.Name")
}

func (m *machine) start() error {
	_, err := m.aws("ec2", "start-instances", "--instance-ids", m.id)
	return err
}

func (m *machine) stop() error {
	_, err := m.aws("ec2", "stop-instances", "--instance-ids", m.id)
	return err
}

func (m *machine) wait(condition string) error {
	_, err := m.aws("ec2", "wait", condition, "--instance-ids", m.id)
	return err
}

func (m *machine) loginHint() string {
	if m.profile == "" {
		return "Check your AWS credentials."
	}
	return "If your AWS session has expired: aws sso login --profile " + m.profile
}
