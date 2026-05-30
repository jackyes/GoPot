//go:build !windows

package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

func TestSetupSignalHandling_CancelsOnSIGINT(t *testing.T) {
	ctx := setupSignalHandling()

	// Send SIGINT to our own process
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatalf("Failed to find process: %v", err)
	}
	p.Signal(syscall.SIGINT)

	select {
	case <-ctx.Done():
		// Expected - context was cancelled
	case <-time.After(500 * time.Millisecond):
		t.Error("Context was not cancelled after SIGINT")
	}
}

func TestSetupSignalHandling_CancelsOnSIGTERM(t *testing.T) {
	ctx := setupSignalHandling()

	// Send SIGTERM to our own process
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatalf("Failed to find process: %v", err)
	}
	p.Signal(syscall.SIGTERM)

	select {
	case <-ctx.Done():
		// Expected
	case <-time.After(500 * time.Millisecond):
		t.Error("Context was not cancelled after SIGTERM")
	}
}
