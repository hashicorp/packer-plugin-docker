// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

package docker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
)

type StepConnectDocker struct{}

func (s *StepConnectDocker) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	config, ok := state.Get("config").(*Config)
	if !ok {
		err := fmt.Errorf("error encountered obtaining docker config")
		state.Put("error", err)
		return multistep.ActionHalt
	}

	containerId := state.Get("container_id").(string)
	driver := state.Get("driver").(Driver)
	tempDir := state.Get("temp_dir").(string)

	// Get the version so we can pass it to the communicator
	version, err := driver.Version()
	if err != nil {
		state.Put("error", err)
		return multistep.ActionHalt
	}

	containerUser, err := getContainerUser(config.Executable, config.dockerEnv(), containerId)
	if err != nil {
		state.Put("error", err)
		return multistep.ActionHalt
	}

	// Create the communicator that talks to Docker via various
	// os/exec tricks.
	if config.WindowsContainer {
		comm := &WindowsContainerCommunicator{Communicator{
			Executable:    config.Executable,
			Env:           config.dockerEnv(),
			ContainerID:   containerId,
			HostDir:       tempDir,
			ContainerDir:  config.ContainerDir,
			Version:       version,
			Config:        config,
			ContainerUser: containerUser,
			EntryPoint:    []string{"powershell"},
		},
		}
		state.Put("communicator", comm)

	} else {
		comm := &Communicator{
			Executable:    config.Executable,
			Env:           config.dockerEnv(),
			ContainerID:   containerId,
			HostDir:       tempDir,
			ContainerDir:  config.ContainerDir,
			Version:       version,
			Config:        config,
			ContainerUser: containerUser,
			EntryPoint:    []string{"/bin/sh", "-c"},
		}
		state.Put("communicator", comm)
	}
	return multistep.ActionContinue
}

func (s *StepConnectDocker) Cleanup(state multistep.StateBag) {}

func getContainerUser(executable string, env []string, containerId string) (string, error) {
	stdout, err := dockerCommand(executable, env, "inspect", "--format", "{{.Config.User}}", containerId).Output()
	if err != nil {
		errStr := fmt.Sprintf("Failed to inspect the container: %s", err)
		if ee, ok := err.(*exec.ExitError); ok {
			errStr = fmt.Sprintf("%s, %s", errStr, ee.Stderr)
		}
		return "", errors.New(errStr)
	}
	return strings.TrimSpace(string(stdout)), nil
}
