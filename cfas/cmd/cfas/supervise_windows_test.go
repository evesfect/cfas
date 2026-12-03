package main

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestServicesEndWithAKilledSupervisor(t *testing.T) {
	t.Parallel()
	supervisor := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "supervisor")
	out, err := supervisor.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := supervisor.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Fscan(out, &pid); err != nil {
		t.Fatalf("supervisor gave no service: %v", err)
	}
	service, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}

	supervisor.Process.Kill()
	supervisor.Wait()
	ended := make(chan struct{})
	go func() {
		service.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second): // fails the test instead of hanging it
		service.Kill()
		t.Fatal("the service outlived its killed supervisor")
	}
}
