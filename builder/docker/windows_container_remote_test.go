// Copyright IBM Corp. 2013, 2025
// SPDX-License-Identifier: MPL-2.0

package docker

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"
)

// fakeDockerDirEnv makes the test binary act as a fake docker CLI that
// emulates the PowerShell scripts of the remote Windows communicator, storing
// container files in that directory.
const fakeDockerDirEnv = "PACKER_TEST_FAKE_DOCKER_DIR"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeDockerDirEnv); dir != "" {
		os.Exit(fakeDocker(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

var fakeDockerPathRe = regexp.MustCompile(`(?:FromPSPath\(|-Path )'((?:[^']|'')*)'`)

func fakeDockerFile(dir, containerPath string) string {
	r := strings.NewReplacer(":", "_", `\`, "_", "/", "_")
	return filepath.Join(dir, r.Replace(containerPath))
}

func fakeDocker(dir string, args []string) int {
	if os.Getenv("DOCKER_HOST") != "tcp://remote:2376" {
		fmt.Fprintln(os.Stderr, "DOCKER_HOST was not passed to docker")
		return 3
	}
	if len(args) < 2 || args[0] != "exec" || args[len(args)-2] != "-EncodedCommand" {
		fmt.Fprintf(os.Stderr, "unexpected args: %v\n", args)
		return 2
	}

	raw, err := base64.StdEncoding.DecodeString(args[len(args)-1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	codes := make([]uint16, len(raw)/2)
	for i := range codes {
		codes[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	script := string(utf16.Decode(codes))

	m := fakeDockerPathRe.FindStringSubmatch(script)
	if m == nil {
		fmt.Fprintf(os.Stderr, "no path in script: %s\n", script)
		return 2
	}
	path := strings.ReplaceAll(m[1], "''", "'")

	switch {
	case strings.Contains(script, "FromBase64Transform"):
		data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, os.Stdin))
		if err == nil {
			err = os.WriteFile(fakeDockerFile(dir, path), data, 0644)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	case strings.Contains(script, "ToBase64Transform"):
		data, err := os.ReadFile(fakeDockerFile(dir, path))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Print(base64.StdEncoding.EncodeToString(data))
	case strings.Contains(script, "New-Item -ItemType Directory"):
		if err := os.WriteFile(fakeDockerFile(dir, path)+".dir", nil, 0644); err != nil {
			return 1
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown script: %s\n", script)
		return 2
	}
	return 0
}

func testRemoteWindowsCommunicator(t *testing.T) (*WindowsContainerCommunicator, string) {
	dir := t.TempDir()
	config := &Config{DockerHost: "tcp://remote:2376"}
	env := append(config.dockerEnv(), fakeDockerDirEnv+"="+dir)
	return &WindowsContainerCommunicator{Communicator{
		Executable:  os.Args[0],
		Env:         env,
		ContainerID: "container",
		HostDir:     t.TempDir(),
		Config:      config,
	}}, dir
}

func TestWindowsContainerCommunicator_remoteUploadDownload(t *testing.T) {
	comm, dir := testRemoteWindowsCommunicator(t)

	// Binary content that includes bytes a text stream could mangle.
	content := []byte("line1\r\nline2\n\x00\xff\x1a it's done")
	if err := comm.Upload(`C:\it's\file.bin`, bytes.NewReader(content), nil); err != nil {
		t.Fatalf("upload failed: %s", err)
	}
	got, err := os.ReadFile(fakeDockerFile(dir, `C:\it's\file.bin`))
	if err != nil {
		t.Fatalf("uploaded file missing: %s", err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("uploaded content mismatch: %q", got)
	}

	var out bytes.Buffer
	if err := comm.Download(`C:\it's\file.bin`, &out); err != nil {
		t.Fatalf("download failed: %s", err)
	}
	if !bytes.Equal(out.Bytes(), content) {
		t.Fatalf("downloaded content mismatch: %q", out.Bytes())
	}

	if err := comm.Download(`C:\missing`, &out); err == nil {
		t.Fatal("download of a missing file should fail")
	}
}

func TestWindowsContainerCommunicator_remoteUploadDir(t *testing.T) {
	comm, dir := testRemoteWindowsCommunicator(t)

	src := filepath.Join(t.TempDir(), "scripts")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.ps1"), []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "b.ps1"), []byte("b"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := comm.UploadDir("C:/dst", src, nil); err != nil {
		t.Fatalf("upload dir failed: %s", err)
	}

	for path, want := range map[string]string{
		"C:/dst/scripts/a.ps1":     "a",
		"C:/dst/scripts/sub/b.ps1": "b",
	} {
		got, err := os.ReadFile(fakeDockerFile(dir, path))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v", path, got, err)
		}
	}
	for _, d := range []string{"C:/dst/scripts", "C:/dst/scripts/sub"} {
		if _, err := os.Stat(fakeDockerFile(dir, d) + ".dir"); err != nil {
			t.Errorf("directory %s was not created", d)
		}
	}
}

func TestEncodePowershell(t *testing.T) {
	// "ab" in UTF-16LE is 61 00 62 00.
	if got := encodePowershell("ab"); got != base64.StdEncoding.EncodeToString([]byte{0x61, 0, 0x62, 0}) {
		t.Fatalf("bad encoding: %s", got)
	}
}
