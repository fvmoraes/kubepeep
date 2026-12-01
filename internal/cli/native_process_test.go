package cli

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNativeBinaryLifecycleBlackBox(t *testing.T) {
	if os.Getenv("KUBEPEEP_NATIVE_BLACKBOX") != "1" {
		t.Skip("set KUBEPEEP_NATIVE_BLACKBOX=1 on an isolated native runner")
	}
	_, source, _, ok := stdruntime.Caller(0)
	if !ok {
		t.Fatal("could not resolve test source path")
	}
	repository := filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))
	executable := filepath.Join(t.TempDir(), "kubePeep")
	if stdruntime.GOOS == "windows" {
		executable += ".exe"
	}
	build := exec.Command("go", "build", "-trimpath", "-o", executable, "./cmd/kubePeep")
	build.Dir = repository
	build.Env = replaceProcessEnvironment(os.Environ(), map[string]string{"CGO_ENABLED": "0"})
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native binary: %v\n%s", err, output)
	}

	testHome := t.TempDir()
	kubeconfig := filepath.Join(testHome, "empty.kubeconfig")
	if err := os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	processEnvironment := replaceProcessEnvironment(os.Environ(), map[string]string{
		"HOME":         testHome,
		"USERPROFILE":  testHome,
		"LOCALAPPDATA": testHome,
		"KUBECONFIG":   kubeconfig,
	})
	port := nativeAvailablePort(t)
	start := exec.Command(executable, "start", "--no-browser", "--port", strconv.Itoa(port), "--kubeconfig", kubeconfig)
	start.Env = processEnvironment
	ready := make(chan struct{})
	stdout := &nativeProcessOutput{ready: ready}
	var stderr bytes.Buffer
	start.Stdout = stdout
	start.Stderr = &stderr
	start.WaitDelay = 5 * time.Second
	if err := start.Start(); err != nil {
		t.Fatal(err)
	}
	processDone := make(chan struct{})
	var exitErr error
	go func() {
		exitErr = start.Wait()
		close(processDone)
	}()
	t.Cleanup(func() {
		select {
		case <-processDone:
		default:
			_ = start.Process.Kill()
			<-processDone
		}
	})

	// A cold launch on a shared native runner can take longer than shutdown.
	const startupTimeout = 45 * time.Second
	select {
	case <-ready:
	case <-processDone:
		t.Fatalf("native binary exited before readiness: %v; stdout=%q stderr=%q", exitErr, stdout.output.String(), stderr.String())
	case <-time.After(startupTimeout):
		_ = start.Process.Kill()
		<-processDone
		t.Fatalf("native binary did not become ready within %v; stdout=%q stderr=%q", startupTimeout, stdout.output.String(), stderr.String())
	}

	if code, output := runNativeCommand(t, executable, processEnvironment, "status"); code != ExitSuccess || !strings.Contains(output, "running pid=") {
		t.Fatalf("status exit=%d output=%q", code, output)
	}
	if code, output := runNativeCommand(t, executable, processEnvironment, "stop"); code != ExitSuccess || !strings.Contains(output, "stop requested pid=") {
		t.Fatalf("stop exit=%d output=%q", code, output)
	}
	select {
	case <-processDone:
		if exitErr != nil {
			t.Fatalf("foreground process exit: %v stderr=%q", exitErr, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("foreground process survived authenticated stop")
	}
	if code, output := runNativeCommand(t, executable, processEnvironment, "status"); code != ExitDegraded || output != "not running\n" {
		t.Fatalf("post-stop status exit=%d output=%q", code, output)
	}
}

type nativeProcessOutput struct {
	output bytes.Buffer
	ready  chan struct{}
}

func (out *nativeProcessOutput) Write(p []byte) (int, error) {
	n, err := out.output.Write(p)
	if out.ready != nil {
		output := out.output.Bytes()
		if bytes.HasPrefix(output, []byte("running pid=")) || bytes.Contains(output, []byte("\nrunning pid=")) {
			close(out.ready)
			out.ready = nil
		}
	}
	return n, err
}

func runNativeCommand(t *testing.T, executable string, environment []string, arguments ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, arguments...)
	command.Env = environment
	output, err := command.CombinedOutput()
	if err == nil {
		return 0, string(output)
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(output)
	}
	t.Fatalf("run %v: %v output=%q", arguments, err, output)
	return -1, string(output)
}

func replaceProcessEnvironment(base []string, replacements map[string]string) []string {
	result := make([]string, 0, len(base)+len(replacements))
	for _, entry := range base {
		key, _, found := strings.Cut(entry, "=")
		if found {
			if _, replace := replacements[strings.ToUpper(key)]; replace {
				continue
			}
		}
		result = append(result, entry)
	}
	for key, value := range replacements {
		result = append(result, key+"="+value)
	}
	return result
}

func nativeAvailablePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}
