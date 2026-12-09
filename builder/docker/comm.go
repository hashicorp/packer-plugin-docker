// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

package docker

import (
	"log"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
)

// commHost returns the host the ssh / winrm communicator connects to: the
// configured ssh_host / winrm_host, the Docker host when the communicator
// port is published there, or else the IP address of the container.
func commHost(config *Config) func(multistep.StateBag) (string, error) {
	return func(state multistep.StateBag) (string, error) {
		if host := config.Comm.Host(); host != "" {
			log.Printf("Using host value: %s", host)
			return host, nil
		}
		if config.ExposeCommunicator {
			host := dockerHostAddress(config.DockerHost)
			log.Printf("Using the Docker host for the exposed communicator: %s", host)
			return host, nil
		}
		containerId := state.Get("container_id").(string)
		driver := state.Get("driver").(Driver)
		return driver.IPAddress(containerId)
	}
}

// commPort returns the port the ssh / winrm communicator connects to: the
// port published on the Docker host when the communicator is exposed, or
// else the configured ssh_port / winrm_port.
func commPort(config *Config) func(multistep.StateBag) (int, error) {
	return func(state multistep.StateBag) (int, error) {
		if config.ExposeCommunicator && config.ExposedCommunicatorPort != 0 {
			return config.ExposedCommunicatorPort, nil
		}
		return config.Comm.Port(), nil
	}
}
