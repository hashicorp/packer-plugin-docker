// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

package docker

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
)

func TestValidateDockerHost(t *testing.T) {
	valid := []string{
		"tcp://docker-host:2376",
		"tcp://10.0.0.5:2375",
		"ssh://user@docker-host",
		"https://docker-host:2376",
		"unix:///var/run/docker.sock",
		"npipe:////./pipe/docker_engine",
		"fd://",
	}
	for _, h := range valid {
		if err := validateDockerHost(h); err != nil {
			t.Errorf("%q should be valid: %s", h, err)
		}
	}

	invalid := []string{
		"docker-host:2376",
		"ftp://docker-host",
		"tcp://",
		"ssh://",
	}
	for _, h := range invalid {
		if err := validateDockerHost(h); err == nil {
			t.Errorf("%q should be invalid", h)
		}
	}
}

func TestIsRemoteDockerHost(t *testing.T) {
	cases := map[string]bool{
		"":                               false,
		"unix:///var/run/docker.sock":    false,
		"npipe:////./pipe/docker_engine": false,
		"fd://":                          false,
		"tcp://docker-host:2376":         true,
		"ssh://user@docker-host":         true,
	}
	for host, want := range cases {
		if got := isRemoteDockerHost(host); got != want {
			t.Errorf("isRemoteDockerHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestDockerHostAddress(t *testing.T) {
	cases := map[string]string{
		"":                            "127.0.0.1",
		"unix:///var/run/docker.sock": "127.0.0.1",
		"tcp://docker-host:2376":      "docker-host",
		"ssh://user@10.1.2.3:2222":    "10.1.2.3",
		"tcp://[fd00::1]:2376":        "fd00::1",
	}
	for host, want := range cases {
		if got := dockerHostAddress(host); got != want {
			t.Errorf("dockerHostAddress(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestDockerHostEnv(t *testing.T) {
	if env := dockerHostEnv("", false, ""); env != nil {
		t.Fatalf("expected nil env without configuration, got %d entries", len(env))
	}

	env := dockerHostEnv("tcp://docker-host:2376", true, "/certs")
	for _, want := range []string{
		"DOCKER_HOST=tcp://docker-host:2376",
		"DOCKER_TLS_VERIFY=1",
		"DOCKER_CERT_PATH=/certs",
	} {
		if !containsString(env, want) {
			t.Errorf("env is missing %q", want)
		}
	}

	cmd := dockerCommand("docker", env, "ps")
	if !containsString(cmd.Env, "DOCKER_HOST=tcp://docker-host:2376") {
		t.Error("dockerCommand did not set the environment")
	}
}

func TestPsQuote(t *testing.T) {
	if got := psQuote(`C:\it's here`); got != `'C:\it''s here'` {
		t.Fatalf("bad quoting: %s", got)
	}
}

func TestConfigPrepare_dockerHost(t *testing.T) {
	raw := testConfig()
	raw["docker_host"] = "tcp://docker-host:2376"
	raw["docker_tls_verify"] = true
	raw["docker_cert_path"] = "/certs"
	var c Config
	warns, err := c.Prepare(raw)
	testConfigOk(t, warns, err)
	if !c.isRemote() {
		t.Fatal("tcp docker_host should be remote")
	}
	if !containsString(c.dockerEnv(), "DOCKER_CERT_PATH=/certs") {
		t.Fatal("dockerEnv is missing the cert path")
	}

	raw = testConfig()
	raw["docker_host"] = "docker-host:2376"
	c = Config{}
	warns, err = c.Prepare(raw)
	testConfigErr(t, warns, err)
}

func TestConfigPrepare_exposeCommunicator(t *testing.T) {
	// Not valid with the docker communicator.
	raw := testConfig()
	raw["expose_communicator"] = true
	var c Config
	warns, err := c.Prepare(raw)
	testConfigErr(t, warns, err)

	// Defaults to the communicator port.
	raw = testConfig()
	raw["expose_communicator"] = true
	raw["communicator"] = "winrm"
	raw["winrm_username"] = "packer"
	c = Config{}
	warns, err = c.Prepare(raw)
	testConfigOk(t, warns, err)
	if c.ExposedCommunicatorPort != 5985 {
		t.Fatalf("expected port 5985, got %d", c.ExposedCommunicatorPort)
	}
	if got := c.exposedCommunicatorPublish(); got != "5985:5985" {
		t.Fatalf("bad publish value: %s", got)
	}

	// Custom host port.
	raw = testConfig()
	raw["expose_communicator"] = true
	raw["exposed_communicator_port"] = 2222
	raw["communicator"] = "ssh"
	raw["ssh_username"] = "packer"
	c = Config{}
	warns, err = c.Prepare(raw)
	testConfigOk(t, warns, err)
	if got := c.exposedCommunicatorPublish(); got != "2222:22" {
		t.Fatalf("bad publish value: %s", got)
	}

	// Out of range.
	raw["exposed_communicator_port"] = 70000
	c = Config{}
	_, err = c.Prepare(raw)
	if err == nil {
		t.Fatal("should error on an invalid port")
	}
}

func TestCommHostAndPort(t *testing.T) {
	state := testState(t)
	state.Put("container_id", "abc")
	driver := state.Get("driver").(*MockDriver)
	driver.IPAddressResult = "172.17.0.2"

	c := &Config{}
	c.Comm.Type = "ssh"
	c.Comm.SSHPort = 22

	host, _ := commHost(c)(state)
	if host != "172.17.0.2" {
		t.Fatalf("expected the container IP, got %s", host)
	}

	c.ExposeCommunicator = true
	c.ExposedCommunicatorPort = 2222
	c.DockerHost = "tcp://docker-host:2376"
	host, _ = commHost(c)(state)
	if host != "docker-host" {
		t.Fatalf("expected the docker host, got %s", host)
	}
	port, _ := commPort(c)(state)
	if port != 2222 {
		t.Fatalf("expected the exposed port, got %d", port)
	}

	c.Comm.SSHHost = "override"
	host, _ = commHost(c)(state)
	if host != "override" {
		t.Fatalf("expected ssh_host to win, got %s", host)
	}

	c.ExposeCommunicator = false
	port, _ = commPort(c)(state)
	if port != 22 {
		t.Fatalf("expected the communicator port, got %d", port)
	}
}

func TestStepRun_remoteDockerHost(t *testing.T) {
	state := testStepRunState(t)
	config := state.Get("config").(*Config)
	config.DockerHost = "tcp://docker-host:2376"
	config.PublishPorts = []string{"8080:80"}
	config.Comm.Type = "winrm"
	config.Comm.WinRMPort = 5985
	config.ExposeCommunicator = true
	config.ExposedCommunicatorPort = 15985

	step := new(StepRun)
	defer step.Cleanup(state)
	if action := step.Run(context.Background(), state); action != multistep.ActionContinue {
		t.Fatalf("bad action: %#v", action)
	}

	driver := state.Get("driver").(*MockDriver)
	if _, ok := driver.StartConfig.Volumes["/foo"]; ok {
		t.Fatal("the local temp dir must not be mounted with a remote daemon")
	}
	if got := strings.Join(driver.StartConfig.Publish, ","); got != "8080:80,15985:5985" {
		t.Fatalf("bad published ports: %s", got)
	}
}

func TestStepRun_localDockerHostMountsTempDir(t *testing.T) {
	state := testStepRunState(t)
	config := state.Get("config").(*Config)
	config.DockerHost = "unix:///var/run/docker.sock"

	step := new(StepRun)
	defer step.Cleanup(state)
	if action := step.Run(context.Background(), state); action != multistep.ActionContinue {
		t.Fatalf("bad action: %#v", action)
	}

	driver := state.Get("driver").(*MockDriver)
	if _, ok := driver.StartConfig.Volumes["/foo"]; !ok {
		t.Fatal("the temp dir should be mounted with a local daemon")
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
