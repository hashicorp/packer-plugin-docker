// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

package docker

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

// dockerHostEnv returns the environment to run the docker CLI with so that it
// talks to the given daemon. It returns nil when nothing is configured, in
// which case the commands inherit Packer's environment unchanged.
func dockerHostEnv(host string, tlsVerify bool, certPath string) []string {
	if host == "" && !tlsVerify && certPath == "" {
		return nil
	}

	env := os.Environ()
	if host != "" {
		env = append(env, "DOCKER_HOST="+host)
	}
	if tlsVerify {
		env = append(env, "DOCKER_TLS_VERIFY=1")
	}
	if certPath != "" {
		env = append(env, "DOCKER_CERT_PATH="+certPath)
	}
	return env
}

// dockerCommand creates a docker CLI command that uses the given environment
// (see dockerHostEnv). A nil env inherits the current process environment.
func dockerCommand(executable string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(executable, args...)
	cmd.Env = env
	return cmd
}

// validateDockerHost checks that the value looks like an address the docker
// CLI accepts for DOCKER_HOST.
func validateDockerHost(host string) error {
	u, err := url.Parse(host)
	if err != nil {
		return fmt.Errorf("docker_host %q is not a valid address: %s", host, err)
	}
	switch u.Scheme {
	case "tcp", "ssh", "http", "https":
		if u.Hostname() == "" {
			return fmt.Errorf("docker_host %q has no host name", host)
		}
	case "unix", "npipe", "fd":
	default:
		return fmt.Errorf("docker_host %q must start with one of tcp://, ssh://, http://, https://, unix://, npipe:// or fd://", host)
	}
	return nil
}

// isRemoteDockerHost reports whether the daemon behind host runs on another
// machine, so that paths of the machine running Packer cannot be bind-mounted
// into containers.
func isRemoteDockerHost(host string) bool {
	if host == "" {
		return false
	}
	u, err := url.Parse(host)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "unix", "npipe", "fd":
		return false
	}
	return true
}

// dockerHostAddress returns the host name or IP of the machine running the
// docker daemon, used to reach ports published by the build container.
// Local sockets map to the loopback address.
func dockerHostAddress(host string) string {
	if !isRemoteDockerHost(host) {
		return "127.0.0.1"
	}
	u, err := url.Parse(host)
	if err != nil || u.Hostname() == "" {
		return "127.0.0.1"
	}
	return u.Hostname()
}

// psQuote quotes s as a single-quoted PowerShell string literal.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
