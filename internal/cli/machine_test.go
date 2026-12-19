package cli

import "testing"

const sshG = `user ec2-user
hostname i-0abc1234def567890
port 22
controlmaster false
proxycommand sh -c "aws ssm start-session --target %h --document-name AWS-StartSSHSession --parameters 'portNumber=%p' --profile build-account --region eu-west-1"
serveraliveinterval 30
`

func TestParseSSHConfigFindsInstanceProfileAndRegion(t *testing.T) {
	m, err := parseSSHConfig("space-main", sshG)
	if err != nil {
		t.Fatal(err)
	}
	if m.id != "i-0abc1234def567890" || m.profile != "build-account" || m.region != "eu-west-1" {
		t.Errorf("got %+v", m)
	}
}

func TestHostWithoutAConfigBlockIsReported(t *testing.T) {
	// With no matching Host block, ssh -G echoes the alias back as the host name.
	_, err := parseSSHConfig("space-main", "user someone\nhostname space-main\nport 22\n")
	if err != errNoSSHConfig {
		t.Errorf("err = %v, want errNoSSHConfig", err)
	}
}

func TestOrdinaryHostHasNoMachineToControl(t *testing.T) {
	m, err := parseSSHConfig("devbox", "hostname 10.0.0.5\nport 22\n")
	if err != nil || m != nil {
		t.Errorf("got %+v, %v; want nil, nil", m, err)
	}
}
