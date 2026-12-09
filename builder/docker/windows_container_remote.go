// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

package docker

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// When the Docker daemon runs on another machine, the temporary directory of
// the machine running Packer cannot be mounted into a Windows container, and
// `docker cp` does not work on running Windows containers. These methods
// therefore stream files through `docker exec`: the content is base64 encoded
// on the way in and out, and decoded by PowerShell inside the container.

// remoteUploadScript writes the base64 encoded standard input to dst.
const remoteUploadScript = `$ErrorActionPreference = 'Stop'
$dst = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath(%s)
$dir = Split-Path -Parent $dst
if ($dir -and -not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
$transform = New-Object System.Security.Cryptography.FromBase64Transform([System.Security.Cryptography.FromBase64TransformMode]::IgnoreWhiteSpaces)
$in = New-Object System.Security.Cryptography.CryptoStream([Console]::OpenStandardInput(), $transform, [System.Security.Cryptography.CryptoStreamMode]::Read)
$out = [System.IO.File]::Create($dst)
try { $in.CopyTo($out) } finally { $out.Close(); $in.Close() }
`

// remoteDownloadScript writes src base64 encoded to standard output.
const remoteDownloadScript = `$ErrorActionPreference = 'Stop'
$src = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath(%s)
$transform = New-Object System.Security.Cryptography.ToBase64Transform
$in = New-Object System.Security.Cryptography.CryptoStream([System.IO.File]::OpenRead($src), $transform, [System.Security.Cryptography.CryptoStreamMode]::Read)
$out = [Console]::OpenStandardOutput()
try { $in.CopyTo($out); $out.Flush() } finally { $in.Close() }
`

// remoteMkdirScript creates a directory and its parents.
const remoteMkdirScript = `$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force -Path %s | Out-Null
`

// encodePowershell encodes a script for `powershell -EncodedCommand`, which
// avoids any quoting issues when passing it through `docker exec`.
func encodePowershell(script string) string {
	codes := utf16.Encode([]rune(script))
	buf := make([]byte, 2*len(codes))
	for i, c := range codes {
		binary.LittleEndian.PutUint16(buf[2*i:], c)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

// execPowershell runs script in the container, with the given standard input
// and output (either may be nil).
func (c *WindowsContainerCommunicator) execPowershell(script string, stdin io.Reader, stdout io.Writer) error {
	args := []string{"exec", "-i"}
	if c.Config != nil && c.Config.ExecUser != "" {
		args = append(args, "-u", c.Config.ExecUser)
	}
	args = append(args, c.ContainerID,
		"powershell", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowershell(script))

	var stderr bytes.Buffer
	cmd := c.command(args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s; stderr: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// remoteUpload streams src into the file dst in the container.
func (c *WindowsContainerCommunicator) remoteUpload(dst string, src io.Reader) error {
	log.Printf("Streaming upload to %s in container %s", dst, c.ContainerID)

	pr, pw := io.Pipe()
	go func() {
		enc := base64.NewEncoder(base64.StdEncoding, pw)
		_, err := io.Copy(enc, src)
		if err == nil {
			err = enc.Close()
		}
		pw.CloseWithError(err)
	}()
	defer pr.Close()

	if err := c.execPowershell(fmt.Sprintf(remoteUploadScript, psQuote(dst)), pr, nil); err != nil {
		return fmt.Errorf("Upload of %s failed: %s", dst, err)
	}
	return nil
}

// remoteDownload streams the file src in the container to dst.
func (c *WindowsContainerCommunicator) remoteDownload(src string, dst io.Writer) error {
	log.Printf("Streaming download of %s from container %s", src, c.ContainerID)

	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(dst, base64.NewDecoder(base64.StdEncoding, pr))
		// Drain the rest so the docker command never blocks on a full pipe.
		//nolint:errcheck
		io.Copy(io.Discard, pr)
		done <- err
	}()

	err := c.execPowershell(fmt.Sprintf(remoteDownloadScript, psQuote(src)), nil, pw)
	pw.Close()
	copyErr := <-done
	if err != nil {
		return fmt.Errorf("Download of %s failed: %s", src, err)
	}
	if copyErr != nil {
		return fmt.Errorf("Download of %s failed: %s", src, copyErr)
	}
	return nil
}

// remoteMkdir creates the directory dir in the container.
func (c *WindowsContainerCommunicator) remoteMkdir(dir string) error {
	if err := c.execPowershell(fmt.Sprintf(remoteMkdirScript, psQuote(dir)), nil, nil); err != nil {
		return fmt.Errorf("Creating directory %s failed: %s", dir, err)
	}
	return nil
}

// remoteUploadDir uploads the directory tree src to dst in the container,
// file by file, with the same destination rules as UploadDir.
func (c *WindowsContainerCommunicator) remoteUploadDir(dst string, src string) error {
	containerDst := dst
	if src[len(src)-1] != '/' {
		containerDst = joinContainerPath(dst, filepath.Base(src))
	}

	walkFn := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		relpath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := containerDst
		if relpath != "." {
			target = joinContainerPath(containerDst, relpath)
		}

		if info.IsDir() {
			return c.remoteMkdir(target)
		}

		// Regular files and symlinks to files: upload the content.
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return c.remoteUpload(target, f)
	}

	return filepath.Walk(src, walkFn)
}

// joinContainerPath joins a relative host path onto a container path.
func joinContainerPath(base, rel string) string {
	return strings.TrimRight(base, `/\`) + "/" + filepath.ToSlash(rel)
}
