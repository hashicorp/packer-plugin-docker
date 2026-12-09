// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

//go:generate packer-sdc struct-markdown
//go:generate packer-sdc mapstructure-to-hcl2 -type Config,AwsAccessConfig

package docker

import (
	"errors"
	"fmt"
	"os"

	"github.com/hashicorp/packer-plugin-sdk/common"
	"github.com/hashicorp/packer-plugin-sdk/communicator"
	packersdk "github.com/hashicorp/packer-plugin-sdk/packer"
	"github.com/hashicorp/packer-plugin-sdk/template/config"
	"github.com/hashicorp/packer-plugin-sdk/template/interpolate"
	"github.com/mitchellh/mapstructure"
)

var (
	errArtifactNotUsed     = fmt.Errorf("No instructions given for handling the artifact; expected commit, discard, or export_path")
	errArtifactUseConflict = fmt.Errorf("Cannot specify more than one of commit, discard, and export_path")
	errExportPathNotFile   = fmt.Errorf("export_path must be a file, not a directory")
)

type Config struct {
	common.PackerConfig `mapstructure:",squash"`
	Comm                communicator.Config `mapstructure:",squash"`
	// Configuration for a bootstrap image derived from a Dockerfile
	//
	// Specifying this will make the builder run `docker build` on a provided
	// Dockerfile, and this image will then be used to perform the rest of
	// the build process.
	//
	// For more information on the contents of this object, refer to the
	// [Bootstrapping a build with a Dockerfile](#bootstrapping-a-build-with-a-dockerfile)
	// section of this documentation.
	BuildConfig DockerfileBootstrapConfig `mapstructure:"build"`
	// Set the author (e-mail) of a commit.
	Author string `mapstructure:"author"`
	// Dockerfile instructions to add to the commit. Example of instructions
	// are CMD, ENTRYPOINT, ENV, and EXPOSE. Example: [ "USER ubuntu", "WORKDIR
	// /app", "EXPOSE 8080" ]
	Changes []string `mapstructure:"changes"`
	// If true, the container will be committed to an image rather than exported.
	// Default `false`. If `commit` is `false`, then either `discard` must be
	// set to `true` or an `export_path` must be provided.
	Commit bool `mapstructure:"commit" required:"true"`
	// The directory inside container to mount temp directory from host server
	// for work [file provisioner](/packer/docs/provisioners/file). This defaults
	// to c:/packer-files on windows and /packer-files on other systems.
	ContainerDir string `mapstructure:"container_dir" required:"false"`
	// An array of devices which will be accessible in container when it's run
	// without `--privileged` flag.
	Device []string `mapstructure:"device" required:"false"`
	// Throw away the container when the build is complete. This is useful for
	// the [artifice
	// post-processor](/packer/docs/post-processors/artifice).
	Discard bool `mapstructure:"discard" required:"true"`
	// An array of additional [Linux
	// capabilities](https://docs.docker.com/engine/reference/run/#runtime-privilege-and-linux-capabilities)
	// to grant to the container.
	CapAdd []string `mapstructure:"cap_add" required:"false"`
	// An array of [Linux
	// capabilities](https://docs.docker.com/engine/reference/run/#runtime-privilege-and-linux-capabilities)
	// to drop from the container.
	CapDrop []string `mapstructure:"cap_drop" required:"false"`
	// Sets the docker binary to use for running commands.
	//
	// If you want to use a specific version of the docker binary, or a
	// docker alternative for building your container, you can specify this
	// through this option.
	// **Note**: if using an alternative like `podman`, not all options are
	// equivalent, and the build may fail in this case.
	//
	// Defaults to "docker"
	Executable string `mapstructure:"docker_path"`
	// The address of the Docker daemon to run the build on, for example
	// `tcp://docker-host:2376`, `ssh://user@docker-host`,
	// `unix:///var/run/docker.sock` or `npipe:////./pipe/docker_engine`.
	//
	// It is passed to every docker command of the builder as `DOCKER_HOST`,
	// so the container is pulled, built, run, committed and exported by that
	// daemon while Packer and its provisioners keep running on the local
	// machine. This makes it possible, for example, to run Packer and Ansible
	// on Linux or WSL and build a Windows container on a Windows Docker host.
	//
	// When the daemon is remote (any scheme other than `unix://`, `npipe://`
	// and `fd://`), the local temporary directory is not bind-mounted into
	// the container, because it does not exist on the Docker host; files are
	// streamed through `docker cp` / `docker exec` instead. `volumes` always
	// refer to paths on the Docker host.
	//
	// Defaults to the `DOCKER_HOST` environment variable, or the local daemon.
	DockerHost string `mapstructure:"docker_host" required:"false"`
	// If true, verify the Docker daemon's TLS certificate (sets
	// `DOCKER_TLS_VERIFY=1` for the docker commands). Use it together with
	// `docker_cert_path` for a daemon listening on `tcp://`.
	DockerTLSVerify bool `mapstructure:"docker_tls_verify" required:"false"`
	// The directory holding `ca.pem`, `cert.pem` and `key.pem` used to
	// connect to the Docker daemon over TLS (sets `DOCKER_CERT_PATH` for the
	// docker commands).
	DockerCertPath string `mapstructure:"docker_cert_path" required:"false"`
	// An array of ports to publish from the build container, in any format
	// `docker run --publish` accepts. Example: `["5985:5985", "8080:80/tcp"]`.
	// Published ports are bound on the Docker host, which makes the
	// container reachable from outside it, e.g. when using a remote
	// `docker_host`.
	PublishPorts []string `mapstructure:"publish_ports" required:"false"`
	// If true, publish the communicator port of the container (`ssh_port` or
	// `winrm_port`) on the Docker host and connect the `ssh` / `winrm`
	// communicator through it. The communicator host defaults to the host of
	// `docker_host` (or `127.0.0.1` for a local daemon) unless `ssh_host` /
	// `winrm_host` is set. Provisioners that connect on their own, such as
	// Ansible with `use_proxy = false`, get the same host and port.
	//
	// The image must run an SSH or WinRM server that listens on that port.
	// Only valid with the `ssh` and `winrm` communicators.
	ExposeCommunicator bool `mapstructure:"expose_communicator" required:"false"`
	// The port on the Docker host that the communicator port is published
	// to when `expose_communicator` is true. Defaults to the communicator
	// port itself (`ssh_port` or `winrm_port`).
	ExposedCommunicatorPort int `mapstructure:"exposed_communicator_port" required:"false"`
	// Username (UID) to run remote commands with. You can also set the group
	// name/ID if you want: (UID or UID:GID). You may need this if you get
	// permission errors trying to run the shell or other provisioners.
	ExecUser string `mapstructure:"exec_user" required:"false"`
	// The path where the final container will be exported as a tar file.
	ExportPath string `mapstructure:"export_path" required:"true"`
	// The base image for the Docker container that will be started. This image
	// will be pulled from the Docker registry if it doesn't already exist.
	// Any value format that you can provide to `docker pull` is valid.
	// Example: `ubuntu` or `ubuntu:xenial`. If you only provide the repo, Docker
	// will pull the latest image, so setting `ubuntu` is the same as setting
	// `ubuntu:latest`. You can also set a distribution digest. For example,
	// ubuntu@sha256:a0d9e826ab87bd665cfc640598a871b748b4b70a01a4f3d174d4fb02adad07a9
	//
	// This cannot be used at the same time as `build`
	Image string `mapstructure:"image" required:"false"`
	// Set a message for the commit.
	Message string `mapstructure:"message" required:"true"`
	// If true, run the docker container with the `--privileged` flag. This
	// defaults to false if not set.
	Privileged bool `mapstructure:"privileged" required:"false"`
	Pty        bool
	// Set the container runtime. A runtime different from the one installed
	// by default with Docker (`runc`) must be installed and configured.
	// The possible values are (non-exhaustive list):
	// `runsc` for [gVisor](https://gvisor.dev/),
	// `kata-runtime` for [Kata Containers](https://katacontainers.io/),
	// `sysbox-runc` for [Nestybox](https://www.nestybox.com/).
	Runtime string `mapstructure:"runtime" required:"false"`
	// If true, the configured image will be pulled using `docker pull` prior
	// to use. Otherwise, it is assumed the image already exists and can be
	// used. This defaults to true if not set.
	//
	// If using `build`, this field will be ignored, as the `pull` option for
	// this operation will instead have precedence.
	Pull bool `mapstructure:"pull" required:"false"`
	// An array of arguments to pass to docker run in order to run the
	// container. By default this is set to `["-d", "-i", "-t",
	// "--entrypoint=/bin/sh", "--", "{{.Image}}"]` if you are using a linux
	// container, and `["-d", "-i", "-t", "--entrypoint=powershell", "--",
	// "{{.Image}}"]` if you are running a windows container. `{{.Image}}` is a
	// template variable that corresponds to the image template option. Passing
	// the entrypoint option this way will make it the default entrypoint of
	// the resulting image, so running docker run -it --rm  will start the
	// docker image from the /bin/sh shell interpreter; you could run a script
	// or another shell by running docker run -it --rm  -c /bin/bash. If your
	// docker image embeds a binary intended to be run often, you should
	// consider changing the default entrypoint to point to it.
	RunCommand []string `mapstructure:"run_command" required:"false"`
	// An array of additional tmpfs volumes to mount into this container.
	TmpFs []string `mapstructure:"tmpfs" required:"false"`
	// A mapping of additional volumes to mount into this container. The key of
	// the object is the host path, the value is the container path.
	Volumes map[string]string `mapstructure:"volumes" required:"false"`
	// If true, files uploaded to the container will be owned by the user the
	// container is running as. If false, the owner will depend on the version
	// of docker installed in the system. Defaults to true.
	FixUploadOwner bool `mapstructure:"fix_upload_owner" required:"false"`
	// If "true", tells Packer that you are building a Windows container
	// running on a windows host. This is necessary for building Windows
	// containers, because our normal docker bindings do not work for them.
	WindowsContainer bool `mapstructure:"windows_container" required:"false"`
	// Set platform if server is multi-platform capable
	Platform string `mapstructure:"platform" required:"false"`

	// This is used to login to a private docker repository (e.g., dockerhub)
	// to build or pull a private base container. For pushing to a private
	//  repository, see the docker post-processors.
	Login bool `mapstructure:"login" required:"false"`
	// The password to use to authenticate to login.
	LoginPassword string `mapstructure:"login_password" required:"false"`
	// The server address to login to.
	LoginServer string `mapstructure:"login_server" required:"false"`
	// The username to use to authenticate to login.
	LoginUsername string `mapstructure:"login_username" required:"false"`
	// Defaults to false. If true, the builder will login in order to build or
	// pull the image from Amazon EC2 Container Registry (ECR). The builder
	// only logs in for the duration of the build or pull step. If true,
	// login_server is required and login, login_username, and login_password
	// will be ignored. For more information see the section on ECR.
	EcrLogin        bool `mapstructure:"ecr_login" required:"false"`
	AwsAccessConfig `mapstructure:",squash"`

	ctx interpolate.Context
}

// dockerEnv returns the environment the docker CLI runs with, pointing it at
// the configured daemon. nil means the current environment is used unchanged.
func (c *Config) dockerEnv() []string {
	return dockerHostEnv(c.DockerHost, c.DockerTLSVerify, c.DockerCertPath)
}

// isRemote reports whether the configured Docker daemon runs on another
// machine.
func (c *Config) isRemote() bool {
	return isRemoteDockerHost(c.DockerHost)
}

// exposedCommunicatorPublish returns the `--publish` value for the
// communicator port, or "" when the communicator is not exposed.
func (c *Config) exposedCommunicatorPublish() string {
	if !c.ExposeCommunicator {
		return ""
	}
	return fmt.Sprintf("%d:%d", c.ExposedCommunicatorPort, c.Comm.Port())
}

func (c *Config) Prepare(raws ...interface{}) ([]string, error) {

	c.FixUploadOwner = true

	var md mapstructure.Metadata
	err := config.Decode(c, &config.DecodeOpts{
		Metadata:           &md,
		PluginType:         BuilderId,
		Interpolate:        true,
		InterpolateContext: &c.ctx,
		InterpolateFilter: &interpolate.RenderFilter{
			Exclude: []string{
				"run_command",
			},
		},
	}, raws...)
	if err != nil {
		return nil, err
	}

	// Defaults
	if len(c.RunCommand) == 0 {
		c.RunCommand = []string{"-d", "-i", "-t", "--entrypoint=/bin/sh", "--", "{{.Image}}"}
		if c.WindowsContainer {
			c.RunCommand = []string{"-d", "-i", "-t", "--entrypoint=powershell", "--", "{{.Image}}"}
		}
	}

	if c.Executable == "" {
		c.Executable = "docker"
	}

	// Default to the normal Docker type
	if c.Comm.Type == "" {
		c.Comm.Type = "docker"
		if c.WindowsContainer {
			c.Comm.Type = "dockerWindowsContainer"
		}
	}

	var errs *packersdk.MultiError
	var warnings []string

	if !c.BuildConfig.IsDefault() {
		_, err := c.BuildConfig.Prepare()
		if err != nil {
			errs = packersdk.MultiErrorAppend(errs, err)
		}

		if c.Image != "" {
			errs = packersdk.MultiErrorAppend(errs, errors.New("`image` cannot be specified with a build config"))
		}

		if c.Pull {
			warnings = append(warnings, "when running a bootstrap build, the `pull` option is ignored and is replaced by `build.pull` (true by default)")
			c.Pull = false
		}

		c.BuildConfig.Platform = c.Platform

	} else {
		// Default Pull if it wasn't set
		hasPull := false
		for _, k := range md.Keys {
			if k == "pull" {
				hasPull = true
				break
			}
		}

		if !hasPull {
			c.Pull = true
		}

		if c.Image == "" {
			errs = packersdk.MultiErrorAppend(errs,
				errors.New("missing 'image' attribute or 'build' section, either needs to be specified for a build to run."))
		}
	}

	if es := c.Comm.Prepare(&c.ctx); len(es) > 0 {
		errs = packersdk.MultiErrorAppend(errs, es...)
	}

	if c.DockerHost != "" {
		if err := validateDockerHost(c.DockerHost); err != nil {
			errs = packersdk.MultiErrorAppend(errs, err)
		}
	}

	if c.ExposeCommunicator {
		if c.Comm.Type != "ssh" && c.Comm.Type != "winrm" {
			errs = packersdk.MultiErrorAppend(errs, fmt.Errorf(
				"expose_communicator requires the ssh or winrm communicator, got %q", c.Comm.Type))
		}
		if c.ExposedCommunicatorPort == 0 {
			c.ExposedCommunicatorPort = c.Comm.Port()
		}
	} else if c.ExposedCommunicatorPort != 0 {
		warnings = append(warnings, "exposed_communicator_port is ignored unless expose_communicator is true")
	}
	if c.ExposedCommunicatorPort < 0 || c.ExposedCommunicatorPort > 65535 {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf(
			"exposed_communicator_port must be between 1 and 65535, got %d", c.ExposedCommunicatorPort))
	}

	if (c.ExportPath != "" && c.Commit) || (c.ExportPath != "" && c.Discard) || (c.Commit && c.Discard) {
		errs = packersdk.MultiErrorAppend(errs, errArtifactUseConflict)
	}

	if c.ExportPath == "" && !c.Commit && !c.Discard {
		errs = packersdk.MultiErrorAppend(errs, errArtifactNotUsed)
	}

	if c.ExportPath != "" {
		if fi, err := os.Stat(c.ExportPath); err == nil && fi.IsDir() {
			errs = packersdk.MultiErrorAppend(errs, errExportPathNotFile)
		}
	}

	if c.ContainerDir == "" {
		if c.WindowsContainer {
			c.ContainerDir = "c:/packer-files"
		} else {
			c.ContainerDir = "/packer-files"
		}
	}

	if c.EcrLogin && c.LoginServer == "" {
		errs = packersdk.MultiErrorAppend(errs, fmt.Errorf("ECR login requires login server to be provided."))
	}

	if errs != nil && len(errs.Errors) > 0 {
		return warnings, errs
	}

	return warnings, nil
}
