package macproc

import (
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestEnvOf(t *testing.T) {
	words := []byte("pi\x00\x00\x00\x00A=1\x00AB=two=2\x00B=\x00A=3\x00")
	got := envOf(words, []string{"A", "B", "C"})
	if want := map[string]string{"A": "3", "B": ""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := envOf(nil, []string{"A"}); got != nil {
		t.Fatalf("got %v of nothing", got)
	}
}

func TestEnvOfAProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("macOS and Linux only")
	}
	// A program of the user's: macOS keeps the environment of its own
	// (/bin/sleep) to itself.
	cmd := exec.Command(testProgram(t), "-test.run=^TestEnvChild$")
	cmd.Env = append(cmd.Environ(), "ALMA_ENV_CHILD=1", "ALMA_ENV_DIR=/some where/else")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var got map[string]string
	for range 100 {
		if got = Env(cmd.Process.Pid, "ALMA_ENV_DIR", "ALMA_ENV_NONE"); got != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if want := map[string]string{"ALMA_ENV_DIR": "/some where/else"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func testProgram(t *testing.T) string {
	p, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnvChild(t *testing.T) {
	if os.Getenv("ALMA_ENV_CHILD") == "" {
		t.Skip("run by TestEnvOfAProcess")
	}
	time.Sleep(20 * time.Second)
}
