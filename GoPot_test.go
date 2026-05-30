package main

import (
	"context"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// =============================================================================
// isValidPort tests
// =============================================================================

func TestIsValidPort_ValidPorts(t *testing.T) {
	validPorts := []string{"1", "22", "80", "443", "8080", "65535"}
	for _, port := range validPorts {
		if !isValidPort(port) {
			t.Errorf("isValidPort(%q) = false, want true", port)
		}
	}
}

func TestIsValidPort_InvalidPorts(t *testing.T) {
	invalidPorts := []string{"0", "65536", "99999", "-1", "-999", "abc", "", "   ", "80a", "a80", "9999999999999999999"}
	for _, port := range invalidPorts {
		if isValidPort(port) {
			t.Errorf("isValidPort(%q) = true, want false", port)
		}
	}
}

func TestIsValidPort_BoundaryValues(t *testing.T) {
	// Port 0 is invalid (reserved)
	if isValidPort("0") {
		t.Error("isValidPort('0') = true, want false (port 0 is reserved)")
	}
	// Port 1 is the minimum valid
	if !isValidPort("1") {
		t.Error("isValidPort('1') = false, want true")
	}
	// Port 65535 is the maximum valid
	if !isValidPort("65535") {
		t.Error("isValidPort('65535') = false, want true")
	}
	// Port 65536 is out of range
	if isValidPort("65536") {
		t.Error("isValidPort('65536') = true, want false")
	}
}

func TestIsValidPort_LeadingZeros(t *testing.T) {
	// strconv.Atoi handles leading zeros; "080" is valid decimal 80
	if !isValidPort("080") {
		t.Error("isValidPort('080') = false, want true (80 is valid)")
	}
}

func TestIsValidPort_Whitespace(t *testing.T) {
	// Whitespace should be invalid since Atoi fails on it
	if isValidPort(" 80") {
		t.Error("isValidPort(' 80') = true, want false")
	}
	if isValidPort("80 ") {
		t.Error("isValidPort('80 ') = true, want false")
	}
}

// =============================================================================
// handleConnection tests
// =============================================================================

func TestHandleConnection_SendsBanner(t *testing.T) {
	// Set up global state
	fakeBanners = map[string]string{"80": "HTTP/1.1 200 OK\r\n"}
	connectionTimeout = 5 * time.Second
	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	// Track in active connections
	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	// Acquire semaphore before calling
	semaphore <- struct{}{}

	handlerWg.Add(1)
	go handleConnection(server, "80")

	// Read the response
	buf := make([]byte, 4096)
	n, err := client.Read(buf)
	if err != nil {
		t.Fatalf("Failed to read from client: %v", err)
	}
	got := string(buf[:n])
	if got != "HTTP/1.1 200 OK\r\n" {
		t.Errorf("Got %q, want %q", got, "HTTP/1.1 200 OK\r\n")
	}
}

func TestHandleConnection_NoBanner_UsesDefault(t *testing.T) {
	fakeBanners = map[string]string{}
	connectionTimeout = 5 * time.Second
	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	semaphore <- struct{}{}

	handlerWg.Add(1)
	go handleConnection(server, "9999")

	buf := make([]byte, 4096)
	n, err := client.Read(buf)
	if err != nil {
		t.Fatalf("Failed to read from client: %v", err)
	}
	got := string(buf[:n])
	expected := "Authentication failed.\n"
	if got != expected {
		t.Errorf("Got %q, want %q", got, expected)
	}
}

func TestHandleConnection_EmptyBanner(t *testing.T) {
	// Empty string banner should be sent (valid map entry)
	fakeBanners = map[string]string{"80": ""}
	connectionTimeout = 5 * time.Second
	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()

	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	semaphore <- struct{}{}

	handlerWg.Add(1)
	go handleConnection(server, "80")

	// Give time for the write to complete
	time.Sleep(50 * time.Millisecond)

	// Empty write should succeed
	server.Close()
	client.Close()
}

func TestHandleConnection_ClientSendsData(t *testing.T) {
	fakeBanners = map[string]string{"22": "SSH-2.0-OpenSSH\r\n"}
	connectionTimeout = 5 * time.Second
	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()

	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	semaphore <- struct{}{}

	handlerWg.Add(1)
	go handleConnection(server, "22")

	// Read the banner first
	buf := make([]byte, 4096)
	_, err := client.Read(buf)
	if err != nil {
		t.Fatalf("Failed to read banner: %v", err)
	}

	// Send some data
	_, err = client.Write([]byte("SSH-2.0-PuTTY_Release_0.70\r\n"))
	if err != nil {
		t.Fatalf("Failed to write to server: %v", err)
	}

	// Wait for read
	time.Sleep(50 * time.Millisecond)

	server.Close()
	client.Close()
}

func TestHandleConnection_ReadTimeout(t *testing.T) {
	fakeBanners = map[string]string{"21": "220 FTP ready\r\n"}
	connectionTimeout = 50 * time.Millisecond // Short timeout
	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()

	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	semaphore <- struct{}{}

	handlerWg.Add(1)
	done := make(chan struct{})
	go func() {
		handleConnection(server, "21")
		close(done)
	}()

	// Read banner
	buf := make([]byte, 4096)
	_, err := client.Read(buf)
	if err != nil {
		t.Fatalf("Failed to read banner: %v", err)
	}

	// Don't send data - wait for timeout on the read side
	select {
	case <-done:
		// handleConnection returned (expected due to read timeout)
	case <-time.After(2 * time.Second):
		t.Error("handleConnection did not return within expected time")
	}

	client.Close()
}

func TestHandleConnection_WriteTimeout(t *testing.T) {
	fakeBanners = map[string]string{"21": "220 FTP ready\r\n"}
	connectionTimeout = 1 * time.Nanosecond // Immediate timeout
	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()
	defer client.Close()

	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	semaphore <- struct{}{}

	handlerWg.Add(1)
	// This might error on write due to timeout, but shouldn't panic
	handleConnection(server, "21")
	// If we get here without panic, test passes
}

func TestHandleConnection_SemaphoreReleased(t *testing.T) {
	fakeBanners = map[string]string{}
	connectionTimeout = 1 * time.Second // Short timeout for fast read failure
	semaphore = make(chan struct{}, 1)  // Capacity 1
	activeConnections = make(map[net.Conn]struct{})

	server, client := net.Pipe()

	connMutex.Lock()
	activeConnections[server] = struct{}{}
	connMutex.Unlock()

	// Acquire the only slot
	semaphore <- struct{}{}
	// semaphore is now full (cap=1)

	handlerWg.Add(1)
	go handleConnection(server, "80")

	// Read the default banner
	buf := make([]byte, 4096)
	client.Read(buf)

	// Close the client so handleConnection's Read returns immediately with error
	client.Close()

	// Wait for connection to finish and semaphore to be released
	// Now that client is closed, handleConnection's Read will error out
	select {
	case semaphore <- struct{}{}:
		// Success - semaphore was released
		<-semaphore // Clean up
	case <-time.After(3 * time.Second):
		t.Error("Semaphore was not released after handleConnection completed")
	}
}

// =============================================================================
// handleConnection race condition tests
// =============================================================================

func TestHandleConnection_RaceCondition(t *testing.T) {
	fakeBanners = map[string]string{"80": "HTTP/1.1 200 OK\r\n"}
	connectionTimeout = 5 * time.Second
	semaphore = make(chan struct{}, 100)
	activeConnections = make(map[net.Conn]struct{})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			server, client := net.Pipe()

			connMutex.Lock()
			activeConnections[server] = struct{}{}
			connMutex.Unlock()

			semaphore <- struct{}{}

			handlerWg.Add(1)
			go func() {
				handleConnection(server, "80")
			}()

			buf := make([]byte, 4096)
			client.Read(buf)
			client.Close()
			time.Sleep(10 * time.Millisecond)
		}()
	}
	wg.Wait()
}

// =============================================================================
// closeOpenConnections tests
// =============================================================================

func TestCloseOpenConnections_Empty(t *testing.T) {
	activeConnections = make(map[net.Conn]struct{})
	// Should not panic with empty map
	closeOpenConnections()
}

func TestCloseOpenConnections_WithConnections(t *testing.T) {
	activeConnections = make(map[net.Conn]struct{})

	srv1, cli1 := net.Pipe()
	srv2, cli2 := net.Pipe()
	defer cli1.Close()
	defer cli2.Close()

	activeConnections[srv1] = struct{}{}
	activeConnections[srv2] = struct{}{}

	closeOpenConnections()

	// Verify connections are closed
	_, err1 := srv1.Read(make([]byte, 1))
	if err1 == nil {
		t.Error("srv1 should be closed but Read succeeded")
	}
	_, err2 := srv2.Read(make([]byte, 1))
	if err2 == nil {
		t.Error("srv2 should be closed but Read succeeded")
	}

	// Map should be empty
	if len(activeConnections) != 0 {
		t.Errorf("activeConnections len = %d, want 0", len(activeConnections))
	}
}

func TestCloseOpenConnections_RaceCondition(t *testing.T) {
	activeConnections = make(map[net.Conn]struct{})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		srv, cli := net.Pipe()
		defer cli.Close()
		activeConnections[srv] = struct{}{}
	}

	// Concurrent close + modify
	wg.Add(2)
	go func() {
		defer wg.Done()
		closeOpenConnections()
	}()
	go func() {
		defer wg.Done()
		connMutex.Lock()
		for conn := range activeConnections {
			delete(activeConnections, conn)
		}
		connMutex.Unlock()
	}()
	wg.Wait()
}

// =============================================================================
// setupLoggers tests
// =============================================================================

func TestSetupLoggers_DoesNotPanic(t *testing.T) {
	// Remove existing log file if present
	os.Remove("gopot.log")

	// Verify the function runs without panicking
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("setupLoggers panicked: %v", r)
		}
	}()
	setupLoggers()

	// Verify logger is configured by logging without panic
	log.Info().Msg("test log message from TestSetupLoggers_DoesNotPanic")
}

// =============================================================================
// setupSignalHandling tests
// =============================================================================

func TestSetupSignalHandling_ReturnsValidContext(t *testing.T) {
	ctx := setupSignalHandling()

	if ctx == nil {
		t.Fatal("setupSignalHandling returned nil context")
	}
	if ctx.Err() != nil {
		t.Error("Context should not have error before signal")
	}
}

// =============================================================================
// listenOnPort tests
// =============================================================================

func TestListenOnPort_InvalidPort(t *testing.T) {
	// Reset log level to avoid noise
	zerolog.SetGlobalLevel(zerolog.Disabled)

	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})
	connectionTimeout = 5 * time.Second

	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(1)

	// "99999" is not a valid port, but listenOnPort doesn't validate;
	// it tries to listen and gets an error
	go listenOnPort(ctx, "99999", &wg)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Expected: listener fails and wg.Done() is called
	case <-time.After(500 * time.Millisecond):
		t.Error("listenOnPort did not return for invalid port")
	}
}

func TestListenOnPort_ContextCancellation(t *testing.T) {
	zerolog.SetGlobalLevel(zerolog.Disabled)

	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})
	connectionTimeout = 5 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)

	// Use a random ephemeral port by using ":0" which won't work with our code,
	// so let's find an available port
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to find available port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	go listenOnPort(ctx, intToPortString(port), &wg)

	// Give it time to start listening
	time.Sleep(100 * time.Millisecond)

	// Cancel context
	cancel()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Listener stopped
	case <-time.After(2 * time.Second):
		t.Error("listenOnPort did not stop after context cancellation")
	}
}

func TestListenOnPort_AcceptsConnection(t *testing.T) {
	zerolog.SetGlobalLevel(zerolog.Disabled)

	semaphore = make(chan struct{}, 10)
	activeConnections = make(map[net.Conn]struct{})
	connectionTimeout = 5 * time.Second

	// Find available port
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to find available port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)

	go listenOnPort(ctx, intToPortString(port), &wg)

	// Give listener time to start
	time.Sleep(100 * time.Millisecond)

	// Connect to the port
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", intToPortString(port)), 500*time.Millisecond)
	if err != nil {
		t.Fatalf("Failed to connect: %v", err)
	}

	// Read response
	buf := make([]byte, 4096)
	conn.SetReadDeadline(time.Now().Add(1 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Logf("Read error (may be expected): %v", err)
	}
	if n > 0 {
		t.Logf("Received: %q", string(buf[:n]))
	}

	conn.Close()
	cancel()
	wg.Wait()
}

func TestListenOnPort_MultipleConnections(t *testing.T) {
	zerolog.SetGlobalLevel(zerolog.Disabled)

	semaphore = make(chan struct{}, 5)
	activeConnections = make(map[net.Conn]struct{})
	connectionTimeout = 5 * time.Second

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to find available port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go listenOnPort(ctx, intToPortString(port), &wg)
	time.Sleep(100 * time.Millisecond)

	// Send multiple concurrent connections
	var connWg sync.WaitGroup
	var successCount int32

	for i := 0; i < 3; i++ {
		connWg.Add(1)
		go func() {
			defer connWg.Done()
			conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", intToPortString(port)), 1*time.Second)
			if err != nil {
				return
			}
			defer conn.Close()
			atomic.AddInt32(&successCount, 1)

			buf := make([]byte, 4096)
			conn.SetReadDeadline(time.Now().Add(1 * time.Second))
			conn.Read(buf)
		}()
	}
	connWg.Wait()

	if atomic.LoadInt32(&successCount) < 1 {
		t.Error("No connections succeeded")
	}

	cancel()
	wg.Wait()
}

// =============================================================================
// Helper functions
// =============================================================================

func intToPortString(port int) string {
	// Simple int to string conversion
	if port == 0 {
		return "0"
	}
	result := ""
	for port > 0 {
		result = string(rune('0'+port%10)) + result
		port /= 10
	}
	return result
}

// =============================================================================
// Benchmark tests
// =============================================================================

func BenchmarkIsValidPort(b *testing.B) {
	for i := 0; i < b.N; i++ {
		isValidPort("8080")
	}
}

func BenchmarkIsValidPort_Invalid(b *testing.B) {
	for i := 0; i < b.N; i++ {
		isValidPort("invalid")
	}
}
