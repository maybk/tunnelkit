package helper

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tunnelkit/fortivpn"
	"tunnelkit/fortivpn/engine"
	"tunnelkit/fortivpn/fortitest"
	"tunnelkit/internal/helperclient"
	"tunnelkit/internal/ipc"
)

func TestHelperEndToEndWithOTPAndReattach(t *testing.T) {
	gw := fortitest.NewGateway(fortitest.GatewayConfig{
		Users:      map[string]string{"alice": "password123"},
		OTPCode:    map[string]string{"alice": "888999"},
		AssignedIP: netip.MustParseAddr("10.212.0.10"),
		SplitRoutes: []netip.Prefix{
			netip.MustParsePrefix("10.10.0.0/16"),
		},
	})
	defer gw.Close()

	memDev := fortitest.NewMemDevice("utun95", 1400)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	token, err := ipc.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ServeListener(ctx, ln, Options{
			TokenSHA256: ipc.HashToken(token),
			streamLogs:  true,
			Version:     "0.2.0-test",
			ExitGrace:   50 * time.Millisecond,
			EngineOptions: []engine.Option{
				engine.WithDevice(memDev),
			},
		})
	}()

	dialConn := func() *ipc.Conn {
		raw, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("net.Dial: %v", err)
		}
		return ipc.NewConn(raw)
	}

	// 1. Wrong token must be rejected
	badConn := dialConn()
	_, _, err = helperclient.ConnectDial(ctx, badConn, "wrong-token")
	_ = badConn.Close()
	if err == nil {
		t.Fatalf("expected wrong token to be rejected")
	}

	// 2. Valid token connects and starts session
	cli1, _, err := helperclient.ConnectDial(ctx, dialConn(), token)
	if err != nil {
		t.Fatalf("ConnectDial cli1: %v", err)
	}
	defer cli1.Close()

	cfg := fortivpn.Config{
		Host:         gw.Host(),
		Port:         gw.Port(),
		Auth:         fortivpn.AuthPassword,
		Username:     "alice",
		Password:     fortivpn.NewSecret("password123"),
		TrustedCerts: []string{gw.CertFingerprint()},
	}
	if err := cli1.Start(ctx, cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 3. Wait for OTP Prompt and answer it
	var sawConnected bool
	var sawLog bool
	for !sawConnected {
		select {
		case msg, ok := <-cli1.Events():
			if !ok {
				t.Fatal("cli1 Events closed unexpectedly before PhaseConnected")
			}
			if msg.LogLine != "" {
				sawLog = true
			}
			if msg.Prompt != nil {
				if err := cli1.Answer(ctx, msg.Prompt.ID, "888999", false); err != nil {
					t.Fatalf("Answer: %v", err)
				}
			}
			if msg.Event != nil && msg.Event.Phase == fortivpn.PhaseConnected {
				sawConnected = true
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for PhaseConnected")
		}
	}

	if !sawLog {
		t.Fatal("expected helper session logs over IPC")
	}

	// 4. Simulate GUI restart: attach a second client and verify Snapshot is PhaseConnected
	cli2, snap, err := helperclient.ConnectDial(ctx, dialConn(), token)
	if err != nil {
		t.Fatalf("ConnectDial cli2: %v", err)
	}
	defer cli2.Close()

	if snap == nil || snap.Phase != fortivpn.PhaseConnected || snap.Info == nil {
		t.Fatalf("re-attached snapshot = %+v, want PhaseConnected with Info", snap)
	}
	if snap.Info.LocalIP != "10.212.0.10" {
		t.Errorf("snapshot LocalIP = %q, want 10.212.0.10", snap.Info.LocalIP)
	}

	// 5. Stop via cli2 and verify helper exits cleanly
	if err := cli2.Stop(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop: %v", err)
	}

	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("ServeListener returned error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for helper to exit after Stop")
	}
}

func TestLoggerRedactsSensitiveValuesAndFormatsAttrs(t *testing.T) {
	var buf net.Buffers
	w := &testBufferWriter{}
	log := NewLogger(w)
	log.Error("Session failed.", "code", "auth_failed", "cookie", "secret-cookie-123", "detail", "SVPNCOOKIE=abc123xyz&credential=mysecret")
	_ = buf
	got := w.String()
	if got == "" {
		t.Fatal("expected non-empty log output")
	}
	for _, forbidden := range []string{"secret-cookie-123", "abc123xyz", "mysecret"} {
		if contains := (len(got) > 0 && stringContains(got, forbidden)); contains {
			t.Fatalf("log output leaked sensitive value %q: %s", forbidden, got)
		}
	}
	if !stringContains(got, "code=auth_failed") {
		t.Fatalf("expected structured attribute code=auth_failed in log line: %s", got)
	}
}

type testBufferWriter struct {
	b []byte
}

func (w *testBufferWriter) Write(p []byte) (int, error) {
	w.b = append(w.b, p...)
	return len(p), nil
}

func (w *testBufferWriter) String() string {
	return string(w.b)
}

func stringContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestSessionBuffersLogsUntilDesktopReattaches(t *testing.T) {
	state := newSessionState(time.Second)
	writer := sessionLogWriter{state}
	text := "Connecting to gateway.\nSession state restored.\n"
	if _, err := writer.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	server, client := net.Pipe()
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		conn := ipc.NewConn(server)
		hello, err := conn.ReadEnvelope()
		if err != nil {
			done <- err
			return
		}
		done <- state.AttachClient(conn, hello.ID, "test")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cli, _, err := helperclient.ConnectDial(ctx, ipc.NewConn(client), "synthetic-session")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	select {
	case msg := <-cli.Events():
		if msg.LogLine != text {
			t.Fatalf("log backlog: %q", msg.LogLine)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHelperRecoversWithoutVPNConfigAndExits(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	token, err := ipc.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- ServeListener(ctx, ln, Options{TokenSHA256: ipc.HashToken(token), ExitGrace: time.Millisecond})
	}()
	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cli, _, err := helperclient.ConnectDial(ctx, ipc.NewConn(raw), token)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	if err := cli.RecoverNetwork(ctx, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case msg, ok := <-cli.Events():
		if !ok {
			t.Fatal("events channel closed before PhaseDisconnected")
		}
		if msg.Event == nil || msg.Event.Phase != fortivpn.PhaseDisconnected || msg.Event.Err != nil {
			t.Fatalf("recovery unexpectedly started a VPN or failed: %+v", msg)
		}
	case <-ctx.Done():
		t.Fatal("network-only recovery did not finish")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("network-only helper did not exit")
	}
}

func TestHelperFlushesFinalEventBeforeMinimalExitGrace(t *testing.T) {
	for i := range 20 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		token, err := ipc.GenerateToken()
		if err != nil {
			_ = ln.Close()
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		done := make(chan error, 1)
		go func() {
			done <- ServeListener(ctx, ln, Options{TokenSHA256: ipc.HashToken(token), ExitGrace: time.Nanosecond})
		}()
		raw, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			cancel()
			_ = ln.Close()
			t.Fatal(err)
		}
		cli, _, err := helperclient.ConnectDial(ctx, ipc.NewConn(raw), token)
		if err != nil {
			cancel()
			_ = ln.Close()
			t.Fatal(err)
		}
		if err := cli.RecoverNetwork(ctx, nil); err != nil {
			_ = cli.Close()
			cancel()
			_ = ln.Close()
			t.Fatal(err)
		}
		select {
		case msg, ok := <-cli.Events():
			if !ok {
				_ = cli.Close()
				cancel()
				_ = ln.Close()
				t.Fatalf("iteration %d: events channel closed before PhaseDisconnected", i)
			}
			if msg.Event == nil || msg.Event.Phase != fortivpn.PhaseDisconnected || msg.Event.Err != nil {
				_ = cli.Close()
				cancel()
				_ = ln.Close()
				t.Fatalf("iteration %d: unexpected recovery event: %+v", i, msg)
			}
		case <-ctx.Done():
			_ = cli.Close()
			cancel()
			_ = ln.Close()
			t.Fatalf("iteration %d: timed out waiting for PhaseDisconnected", i)
		}
		_ = cli.Close()
		select {
		case err := <-done:
			if err != nil {
				cancel()
				_ = ln.Close()
				t.Fatalf("iteration %d: ServeListener failed: %v", i, err)
			}
		case <-ctx.Done():
			cancel()
			_ = ln.Close()
			t.Fatalf("iteration %d: helper did not exit", i)
		}
		cancel()
		_ = ln.Close()
	}
}

type failOnWriteConn struct {
	net.Conn
	failWrite atomic.Bool
}

func (c *failOnWriteConn) Write(p []byte) (int, error) {
	if c.failWrite.Load() {
		return 0, errors.New("simulated IPC write failure")
	}
	return c.Conn.Write(p)
}

func TestHelperWriterFailureArmsOrphanRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	token, err := ipc.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	state := newSessionState(0)
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	r := &sessionRunner{
		runCtx:     runCtx,
		cancelRun:  cancelRun,
		ln:         ln,
		opts:       Options{TokenSHA256: ipc.HashToken(token), ClientGrace: 60 * time.Millisecond},
		state:      state,
		engineDone: make(chan struct{}),
	}
	r.started.Store(true)

	serverRaw, clientRaw := net.Pipe()
	defer clientRaw.Close()
	wrappedServer := &failOnWriteConn{Conn: serverRaw}
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		r.handleClient(ipc.NewConn(wrappedServer))
	}()

	clientConn := ipc.NewConn(clientRaw)
	if err := clientConn.Send(ipc.TypeHello, 1, ipc.HelloData{
		Protocol: ipc.ProtocolVersion,
		Token:    token,
	}); err != nil {
		t.Fatal(err)
	}
	env, err := clientConn.ReadEnvelope()
	if err != nil || env.Type != ipc.TypeWelcome {
		t.Fatalf("expected welcome, got env=%+v err=%v", env, err)
	}

	// Simulate an IPC write failure while handleClient is still blocked in ReadEnvelope;
	// writeEvents must close the connection without pre-clearing the client so
	// handleClient.defer still arms orphan recovery and cancels runCtx.
	wrappedServer.failWrite.Store(true)
	state.OnEvent(fortivpn.Event{Phase: fortivpn.PhaseReconnecting})

	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("handleClient did not exit after writer failure closed IPC connection")
	}
	select {
	case <-runCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("orphan recovery timer was bypassed after writer failure")
	}
}

func startConnectedTestHelper(t *testing.T, devName string, exitGrace time.Duration) (context.CancelFunc, *helperclient.Client, <-chan error) {
	t.Helper()
	gw := fortitest.NewGateway(fortitest.GatewayConfig{
		Users:      map[string]string{"alice": "password123"},
		AssignedIP: netip.MustParseAddr("10.212.0.10"),
	})
	t.Cleanup(gw.Close)

	memDev := fortitest.NewMemDevice(devName, 1400)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	token, err := ipc.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	serveCtx, cancelServe := context.WithCancel(context.Background())
	t.Cleanup(cancelServe)

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ServeListener(serveCtx, ln, Options{
			TokenSHA256: ipc.HashToken(token),
			streamLogs:  true,
			Version:     "0.2.0-test",
			ExitGrace:   exitGrace,
			EngineOptions: []engine.Option{
				engine.WithDevice(memDev),
			},
		})
	}()

	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("net.Dial: %v", err)
	}
	opCtx, cancelOp := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelOp()

	cli, _, err := helperclient.ConnectDial(opCtx, ipc.NewConn(raw), token)
	if err != nil {
		_ = raw.Close()
		t.Fatalf("ConnectDial: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	cfg := fortivpn.Config{
		Host:         gw.Host(),
		Port:         gw.Port(),
		Auth:         fortivpn.AuthPassword,
		Username:     "alice",
		Password:     fortivpn.NewSecret("password123"),
		TrustedCerts: []string{gw.CertFingerprint()},
	}
	if err := cli.Start(opCtx, cfg); err != nil {
		t.Fatalf("Start: %v", err)
	}

	for {
		select {
		case msg, ok := <-cli.Events():
			if !ok {
				t.Fatal("events channel closed before PhaseConnected")
			}
			if msg.Event != nil && msg.Event.Phase == fortivpn.PhaseConnected {
				return cancelServe, cli, serveDone
			}
		case <-opCtx.Done():
			t.Fatal("timed out waiting for PhaseConnected")
		}
	}
}

func waitHelperDisconnected(t *testing.T, cli *helperclient.Client) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	var logs strings.Builder
	for {
		select {
		case msg, ok := <-cli.Events():
			if !ok {
				t.Fatalf("events channel closed before PhaseDisconnected; logs so far:\n%s", logs.String())
			}
			if msg.LogLine != "" {
				logs.WriteString(msg.LogLine)
			}
			if msg.Event != nil && msg.Event.Phase == fortivpn.PhaseDisconnected {
				if msg.Event.Err != nil {
					t.Fatalf("expected clean PhaseDisconnected, got err=%v", msg.Event.Err)
				}
				return logs.String()
			}
		case <-deadline:
			t.Fatalf("timed out waiting for PhaseDisconnected; logs so far:\n%s", logs.String())
		}
	}
}

func TestHelperFlushesLogsAndTerminalEventOnContextCancel(t *testing.T) {
	cancelServe, cli, serveDone := startConnectedTestHelper(t, "utun96", 200*time.Millisecond)
	cancelServe()

	gotLogs := waitHelperDisconnected(t, cli)
	signalIdx := strings.Index(gotLogs, "Termination signal received, stopping session.")
	cancelIdx := strings.Index(gotLogs, "Cancelling threads...")
	logoutIdx := strings.Index(gotLogs, "Logged out.")
	if signalIdx < 0 {
		t.Fatalf("missing termination signal log line; got:\n%s", gotLogs)
	}
	if cancelIdx < 0 || logoutIdx < 0 {
		t.Fatalf("missing graceful teardown logs; got:\n%s", gotLogs)
	}
	if signalIdx > cancelIdx || cancelIdx > logoutIdx {
		t.Fatalf("unexpected teardown log ordering; got:\n%s", gotLogs)
	}

	_ = cli.Close()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("ServeListener returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeListener did not exit after client closed")
	}
}

func TestHelperExitsPromptlyOnContextCancelBeforeStart(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	token, err := ipc.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- ServeListener(serveCtx, ln, Options{
			TokenSHA256:  ipc.HashToken(token),
			HelloTimeout: 10 * time.Second,
			ExitGrace:    200 * time.Millisecond,
		})
	}()

	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("net.Dial: %v", err)
	}
	opCtx, cancelOp := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelOp()

	cli, _, err := helperclient.ConnectDial(opCtx, ipc.NewConn(raw), token)
	if err != nil {
		_ = raw.Close()
		t.Fatalf("ConnectDial: %v", err)
	}
	defer cli.Close()

	cancelServe()

	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("ServeListener returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ServeListener did not exit promptly when cancelled before start")
	}

	select {
	case _, ok := <-cli.Events():
		if ok {
			t.Fatal("expected client events channel to close after pre-start cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("client connection was not closed after pre-start cancellation")
	}
}

func TestHelperContextCancelUnblocksSlowClientAfterExitGrace(t *testing.T) {
	cancelServe, cli, serveDone := startConnectedTestHelper(t, "utun97", 40*time.Millisecond)
	cancelServe()

	_ = waitHelperDisconnected(t, cli)

	// Intentionally keep cli open to verify ExitGrace still forces teardown.
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("ServeListener returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeListener did not force-close idle client after ExitGrace")
	}

	select {
	case _, ok := <-cli.Events():
		if ok {
			t.Fatal("expected slow client connection to close after ExitGrace")
		}
	case <-time.After(time.Second):
		t.Fatal("slow client events channel remained open after helper exited")
	}
}

func TestHelperRejectsStartAfterShutdownBegins(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	token, err := ipc.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	r := &sessionRunner{
		runCtx:     runCtx,
		cancelRun:  cancelRun,
		ln:         ln,
		opts:       Options{TokenSHA256: ipc.HashToken(token)},
		state:      newSessionState(0),
		closing:    true,
		engineDone: make(chan struct{}),
	}

	serverRaw, clientRaw := net.Pipe()
	defer serverRaw.Close()
	defer clientRaw.Close()

	handled := make(chan struct{})
	go func() {
		defer close(handled)
		r.handleClient(ipc.NewConn(serverRaw))
	}()

	cli, _, err := helperclient.ConnectDial(ctx, ipc.NewConn(clientRaw), token)
	if err != nil {
		t.Fatalf("ConnectDial: %v", err)
	}
	defer cli.Close()

	cfg := fortivpn.Config{
		Host:     "vpn.example.com",
		Port:     443,
		Auth:     fortivpn.AuthPassword,
		Username: "alice",
		Password: fortivpn.NewSecret("password123"),
	}
	err = cli.Start(ctx, cfg)
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("expected shutting down error, got %v", err)
	}
	if r.started.Load() {
		t.Fatal("session must not start after shutdown begins")
	}

	_ = cli.Close()
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("handleClient did not exit after client closed")
	}
}
