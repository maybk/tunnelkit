package vpn

import (
	"context"
	"errors"
	"testing"
	"time"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/helperclient"
	"tunnelkit/internal/profile"
)

func TestMaintenanceOrClosingAndSyncProfileList(t *testing.T) {
	rootDir := t.TempDir()
	store := profile.NewStore(rootDir)
	svc := NewService(rootDir, store, nil)

	if svc.MaintenanceOrClosing() {
		t.Fatal("空闲状态下不应判定为维护或关闭")
	}

	svc.mu.Lock()
	svc.maintenance = true
	svc.mu.Unlock()
	if !svc.MaintenanceOrClosing() {
		t.Fatal("维护态应返回 true")
	}

	svc.mu.Lock()
	svc.maintenance = false
	svc.closing = true
	svc.mu.Unlock()
	if !svc.MaintenanceOrClosing() {
		t.Fatal("关闭态应返回 true")
	}

	svc.mu.Lock()
	svc.closing = false
	svc.mu.Unlock()

	// SyncProfileList 在断开态同步重命名并清理已移除配置的残留错误态。
	const pid = "0123456789abcdef0123456789abcdef"
	svc.mu.Lock()
	svc.state = State{
		Status:      StatusDisconnected,
		Phase:       fortivpn.PhaseDisconnected,
		ProfileID:   pid,
		ProfileName: "旧名称",
		Error:       &Error{Message: "旧错误"},
	}
	svc.mu.Unlock()

	svc.SyncProfileList([]profile.Profile{{ID: pid, Name: "新名称"}})
	if st := svc.State(); st.ProfileName != "新名称" {
		t.Fatalf("应同步更新配置名称，实际: %+v", st)
	}

	svc.SyncProfileList(nil)
	if st := svc.State(); st.ProfileID != "" || st.Error != nil {
		t.Fatalf("已移除配置的断开残留状态应被清理，实际: %+v", st)
	}
}

func TestRunDisconnectedIdleAndActiveLifecycle(t *testing.T) {
	rootDir := t.TempDir()
	store := profile.NewStore(rootDir)
	saved, err := store.Save(profile.Input{
		Name:     "测试网关",
		Host:     "vpn.example.com",
		Port:     443,
		Username: "alice",
		Password: "secret-password",
	})
	if err != nil {
		t.Fatal(err)
	}

	var stopErr error
	launcher := &stubSyncLauncher{
		onStop: func() error { return stopErr },
	}
	svc := NewService(rootDir, store, launcher)

	// 1. 空闲态执行：不断开连接，但全程持有操作门闩阻止并发插队。
	fnRan := false
	disconnected, err := svc.RunDisconnected(context.Background(), func() error {
		fnRan = true
		svc.mu.RLock()
		locked := svc.opRunning
		svc.mu.RUnlock()
		if !locked {
			t.Fatal("RunDisconnected 执行 fn 期间必须持有 opRunning 门闩")
		}
		return nil
	})
	if err != nil || disconnected || !fnRan {
		t.Fatalf("空闲态 RunDisconnected = (disconnected=%v, err=%v, fnRan=%v)", disconnected, err, fnRan)
	}

	// 2. 活跃连接态且断开失败：必须中止并绝不执行 fn。
	if err := svc.Connect(context.Background(), saved.ID); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for svc.State().Status != StatusConnected && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if svc.State().Status != StatusConnected {
		t.Fatalf("expected Connected, got %+v", svc.State())
	}

	stopErr = errors.New("stop failed")
	fnRan = false
	if _, err := svc.RunDisconnected(context.Background(), func() error {
		fnRan = true
		return nil
	}); err == nil {
		t.Fatal("断开失败时 RunDisconnected 必须返回错误")
	}
	if fnRan {
		t.Fatal("断开失败时绝不能执行 fn")
	}

	// 3. 活跃连接态且断开成功：先断开再执行 fn，返回 disconnected=true。
	stopErr = nil
	_ = svc.tickets.Clear()
	if err := svc.Connect(context.Background(), saved.ID); err != nil {
		t.Fatalf("reconnect failed: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for svc.State().Status != StatusConnected && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	disconnected, err = svc.RunDisconnected(context.Background(), func() error {
		fnRan = true
		if svc.State().Status != StatusDisconnected {
			t.Fatalf("执行 fn 前应已完全断开，实际: %+v", svc.State())
		}
		return nil
	})
	if err != nil || !disconnected || !fnRan {
		t.Fatalf("活跃态 RunDisconnected = (disconnected=%v, err=%v, fnRan=%v)", disconnected, err, fnRan)
	}

	// 4. 连接握手（connecting）期间被 cancelInFlight 中止后，也应准确返回 disconnected=true。
	inFlightDone := make(chan struct{})
	svc.mu.Lock()
	svc.state.Status = StatusConnecting
	svc.opRunning = true
	svc.opDone = inFlightDone
	svc.cancelConnect = func() {
		svc.mu.Lock()
		svc.state.Status = StatusDisconnected
		svc.opRunning = false
		svc.cancelConnect = nil
		svc.opDone = nil
		svc.mu.Unlock()
		close(inFlightDone)
	}
	svc.mu.Unlock()

	fnRan = false
	disconnected, err = svc.RunDisconnected(context.Background(), func() error {
		fnRan = true
		return nil
	})
	if err != nil || !disconnected || !fnRan {
		t.Fatalf("连接中态 RunDisconnected = (disconnected=%v, err=%v, fnRan=%v)", disconnected, err, fnRan)
	}

	// 5. 维护态或关闭态下 RunDisconnected 须快速失败，不得干扰进行中操作或执行 fn。
	cancelCalled := false
	svc.mu.Lock()
	svc.maintenance = true
	svc.cancelConnect = func() { cancelCalled = true }
	svc.mu.Unlock()
	fnRan = false
	if _, err := svc.RunDisconnected(context.Background(), func() error {
		fnRan = true
		return nil
	}); !errors.Is(err, ErrMaintenance) {
		t.Fatalf("维护态 RunDisconnected err = %v, want ErrMaintenance", err)
	}
	if cancelCalled || fnRan {
		t.Fatalf("维护态 RunDisconnected 不得触发取消或执行 fn: cancelCalled=%v fnRan=%v", cancelCalled, fnRan)
	}

	svc.mu.Lock()
	svc.maintenance = false
	svc.closing = true
	svc.mu.Unlock()
	if _, err := svc.RunDisconnected(context.Background(), func() error {
		fnRan = true
		return nil
	}); !errors.Is(err, ErrClosed) {
		t.Fatalf("关闭态 RunDisconnected err = %v, want ErrClosed", err)
	}
	svc.mu.Lock()
	svc.closing = false
	svc.cancelConnect = nil
	svc.mu.Unlock()
}

type stubSyncLauncher struct {
	onStop func() error
}

func (l *stubSyncLauncher) Launch(_ context.Context, req helperclient.LaunchRequest) (Conn, helperclient.Ticket, error) {
	ch := make(chan helperclient.Message, 8)
	ch <- helperclient.Message{
		Event: &fortivpn.Event{
			Phase: fortivpn.PhaseConnected,
			Info:  &fortivpn.TunnelInfo{LocalIP: "10.0.0.2", GatewayHost: req.Config.Host},
		},
	}
	return &stubSyncConn{eventsCh: ch, onStop: l.onStop}, helperclient.Ticket{
		Endpoint:    "stub.sock",
		Token:       "tok",
		PID:         999,
		ProfileID:   req.ProfileID,
		ProfileName: req.ProfileName,
	}, nil
}

func (l *stubSyncLauncher) Attach(context.Context, helperclient.Ticket) (Conn, *fortivpn.Event, error) {
	return nil, nil, errors.New("not running")
}

type stubSyncConn struct {
	eventsCh chan helperclient.Message
	onStop   func() error
}

func (c *stubSyncConn) Events() <-chan helperclient.Message                { return c.eventsCh }
func (c *stubSyncConn) Answer(context.Context, string, string, bool) error { return nil }
func (c *stubSyncConn) Close() error                                       { return nil }
func (c *stubSyncConn) Stop(context.Context) error {
	if c.onStop != nil {
		if err := c.onStop(); err != nil {
			return err
		}
	}
	c.eventsCh <- helperclient.Message{Event: &fortivpn.Event{Phase: fortivpn.PhaseDisconnected}}
	close(c.eventsCh)
	return nil
}
