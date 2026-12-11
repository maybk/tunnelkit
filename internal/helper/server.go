package helper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"tunnelkit/fortivpn"
	"tunnelkit/fortivpn/engine"
	"tunnelkit/internal/ipc"
	"tunnelkit/internal/privilege"
)

// Options configures a single-session tunnelkit-helper execution.
type Options struct {
	Endpoint      string
	OwnerID       string
	TokenSHA256   string
	LogPath       string
	JournalPath   string
	Version       string
	HelloTimeout  time.Duration
	PromptTimeout time.Duration
	ExitGrace     time.Duration
	ClientGrace   time.Duration
	EngineOptions []engine.Option
	streamLogs    bool
}

func (o Options) withDefaults(defaultExitGrace time.Duration) Options {
	if o.HelloTimeout <= 0 {
		o.HelloTimeout = 15 * time.Second
	}
	if o.ClientGrace <= 0 {
		o.ClientGrace = 30 * time.Second
	}
	if o.ExitGrace <= 0 {
		o.ExitGrace = defaultExitGrace
	}
	if o.Version == "" {
		o.Version = "dev"
	}
	return o
}

// Serve runs the single-session privileged helper lifecycle:
//  1. Validate the kernel caller identity and fixed endpoint, acquire the system lock.
//  2. Listen on Endpoint restricted to OwnerID and require hello within 15 seconds.
//  3. After authentication and start, recover the protected journal, run the engine,
//     stream redacted logs/events/prompts, and exit when the session terminates.
func Serve(ctx context.Context, opts Options) error {
	opts = opts.withDefaults(500 * time.Millisecond)
	if err := privilege.ValidateEndpoint(opts.OwnerID, opts.Endpoint); err != nil {
		return err
	}
	lock, err := privilege.AcquireSession()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := privilege.PrepareEndpoint(opts.OwnerID); err != nil {
		return err
	}
	journal, err := privilege.JournalPath(opts.OwnerID)
	if err != nil {
		return err
	}
	opts.JournalPath = journal
	opts.LogPath = ""
	opts.streamLogs = true

	ln, err := ipc.Listen(opts.Endpoint, opts.OwnerID)
	if err != nil {
		return err
	}
	defer ln.Close()

	return ServeListener(ctx, ln, opts)
}

// ServeListener runs the helper loop on an already-opened net.Listener (used by unit tests).
func ServeListener(ctx context.Context, ln net.Listener, opts Options) error {
	opts = opts.withDefaults(100 * time.Millisecond)
	logFile, err := OpenLogFile(opts.LogPath)
	if err != nil {
		return fmt.Errorf("helper: open log file: %w", err)
	}
	if logFile != nil {
		defer logFile.Close()
	}
	return serveListener(ctx, ln, opts, NewLogger(logFile))
}

const shutdownFlushTimeout = 2 * time.Second

type sessionRunner struct {
	runCtx        context.Context
	cancelRun     context.CancelFunc
	ln            net.Listener
	opts          Options
	logger        *slog.Logger
	state         *sessionState
	helloTimer    *time.Timer
	started       atomic.Bool
	lifecycleMu   sync.Mutex
	closing       bool
	stopRequested bool
	engineCancel  context.CancelFunc
	engineDone    chan struct{}
	leaseMu       sync.Mutex
	orphanTimer   *time.Timer
	orphanEpoch   uint64
}

func serveListener(ctx context.Context, ln net.Listener, opts Options, logger *slog.Logger) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	state := newSessionState(opts.PromptTimeout)
	if opts.streamLogs {
		logger = NewLogger(sessionLogWriter{state})
	}

	r := &sessionRunner{
		runCtx:     runCtx,
		cancelRun:  cancelRun,
		ln:         ln,
		opts:       opts,
		logger:     logger,
		state:      state,
		engineDone: make(chan struct{}),
	}

	// A successful hello alone must not leave an idle privileged process behind.
	r.helloTimer = time.AfterFunc(opts.HelloTimeout, func() {
		if !r.started.Load() {
			r.cancelRun()
			_ = r.ln.Close()
		}
	})
	defer r.helloTimer.Stop()

	go func() {
		<-runCtx.Done()
		_ = ln.Close()
	}()

	defer r.stopOrphanTimer()

	var (
		wg        sync.WaitGroup
		acceptErr error
	)
	for {
		rawConn, err := ln.Accept()
		if err != nil {
			if runCtx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				acceptErr = err
			}
			break
		}
		wg.Go(func() {
			r.handleClient(ipc.NewConn(rawConn))
		})
	}

	r.shutdown(ctx, &wg)
	return acceptErr
}

func (r *sessionRunner) isClosing() bool {
	r.lifecycleMu.Lock()
	closing := r.closing
	r.lifecycleMu.Unlock()
	return closing
}

func (r *sessionRunner) shutdown(outerCtx context.Context, wg *sync.WaitGroup) {
	r.lifecycleMu.Lock()
	r.closing = true
	started := r.started.Load()
	stopRequested := r.stopRequested
	cancelEngine := r.engineCancel
	r.lifecycleMu.Unlock()

	r.stopOrphanTimer()

	if !started {
		r.state.CloseClient()
		wg.Wait()
		return
	}

	// Initiate and drain: keep the active IPC channel open until the engine
	// finishes graceful teardown and flushes its trailing logs and terminal event.
	select {
	case <-r.engineDone:
	default:
		if outerCtx.Err() != nil && !stopRequested && r.logger != nil {
			r.logger.Info("Termination signal received, stopping session.")
		}
		if cancelEngine != nil {
			cancelEngine()
		}
		<-r.engineDone
	}

	// Teardown: give the client a bounded grace window to read the flushed
	// terminal event and close on its own before forcing the connection shut.
	clientsDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(clientsDone)
	}()

	timer := time.NewTimer(r.opts.ExitGrace)
	defer timer.Stop()
	select {
	case <-clientsDone:
	case <-timer.C:
		r.state.CloseClient()
		<-clientsDone
	}
}

func (r *sessionRunner) stopOrphanTimer() {
	r.leaseMu.Lock()
	defer r.leaseMu.Unlock()
	r.orphanEpoch++
	if r.orphanTimer != nil {
		r.orphanTimer.Stop()
		r.orphanTimer = nil
	}
}

func (r *sessionRunner) scheduleOrphanTimer() {
	r.leaseMu.Lock()
	defer r.leaseMu.Unlock()
	r.orphanEpoch++
	epoch := r.orphanEpoch
	if r.orphanTimer != nil {
		r.orphanTimer.Stop()
	}
	r.orphanTimer = time.AfterFunc(r.opts.ClientGrace, func() {
		r.leaseMu.Lock()
		defer r.leaseMu.Unlock()
		if r.orphanEpoch != epoch || r.state.HasClient() {
			return
		}
		r.cancelRun()
		_ = r.ln.Close()
	})
}

func (r *sessionRunner) authenticateClient(conn *ipc.Conn) bool {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	env, err := conn.ReadEnvelope()
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil || env.Type != ipc.TypeHello {
		_ = conn.Send(ipc.TypeResult, env.ID, ipc.ResultData{ID: env.ID, Error: "expected hello message"})
		return false
	}

	hello, err := ipc.DecodeStrict[ipc.HelloData](env.Data)
	if err != nil {
		_ = conn.Send(ipc.TypeResult, env.ID, ipc.ResultData{ID: env.ID, Error: "invalid hello payload"})
		return false
	}
	if hello.Protocol != ipc.ProtocolVersion {
		_ = conn.Send(ipc.TypeResult, env.ID, ipc.ResultData{ID: env.ID, Error: "protocol_mismatch"})
		return false
	}
	if !ipc.VerifyTokenHash(hello.Token, r.opts.TokenSHA256) {
		_ = conn.Send(ipc.TypeResult, env.ID, ipc.ResultData{ID: env.ID, Error: "unauthorized"})
		return false
	}

	return r.state.AttachClient(conn, env.ID, r.opts.Version) == nil
}

func (r *sessionRunner) handleClient(conn *ipc.Conn) {
	defer conn.Close()
	if !r.authenticateClient(conn) {
		return
	}
	r.stopOrphanTimer()
	defer func() {
		if r.state.ClearClient(conn) && r.started.Load() && !r.isClosing() {
			r.scheduleOrphanTimer()
		}
	}()

	for {
		msg, err := conn.ReadEnvelope()
		if err != nil {
			return
		}
		switch msg.Type {
		case ipc.TypeStart, ipc.TypeRecover:
			r.handleStartOrRecover(conn, msg)
		case ipc.TypeAnswer:
			r.handleAnswer(conn, msg)
		case ipc.TypeStop:
			if r.handleStop(conn, msg) {
				return
			}
		default:
			_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: "unsupported message type"})
		}
	}
}

func (r *sessionRunner) handleStartOrRecover(conn *ipc.Conn, msg ipc.Envelope) {
	recoveryOnly := msg.Type == ipc.TypeRecover
	var startData ipc.StartData
	var recoveryData ipc.RecoverData
	if recoveryOnly {
		var err error
		recoveryData, err = ipc.DecodeStrict[ipc.RecoverData](msg.Data)
		if err != nil {
			_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: "invalid recovery request"})
			return
		}
	} else {
		var err error
		startData, err = ipc.DecodeStrict[ipc.StartData](msg.Data)
		if err != nil {
			_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: err.Error()})
			return
		}
		if cert := startData.Config.ClientCert; cert != nil && (cert.CertPath != "" || cert.KeyPath != "") {
			_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: "client certificate files must be read by the desktop process"})
			return
		}
		if err := startData.Config.Validate(); err != nil {
			_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: err.Error()})
			return
		}
	}
	r.lifecycleMu.Lock()
	if r.closing || r.runCtx.Err() != nil {
		r.lifecycleMu.Unlock()
		_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: "session is shutting down"})
		return
	}
	if !r.started.CompareAndSwap(false, true) {
		r.lifecycleMu.Unlock()
		_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: "session already started"})
		return
	}
	eCtx, eCancel := context.WithCancel(context.Background())
	r.engineCancel = eCancel
	r.lifecycleMu.Unlock()

	if r.helloTimer != nil {
		r.helloTimer.Stop()
	}
	_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID})

	engOpts := make([]engine.Option, 0, len(r.opts.EngineOptions)+2)
	if r.logger != nil {
		engOpts = append(engOpts, engine.WithLogger(r.logger))
	}
	if r.opts.JournalPath != "" {
		engOpts = append(engOpts, engine.WithJournal(r.opts.JournalPath))
	}
	engOpts = append(engOpts, r.opts.EngineOptions...)

	go func(cfg fortivpn.Config) {
		defer func() {
			eCancel()
			close(r.engineDone)
			_ = r.ln.Close()
		}()
		var err error
		if len(recoveryData.Journal) > 0 {
			err = engine.ImportRecoveryJournal(r.opts.JournalPath, recoveryData.Journal)
		}
		if err == nil && r.opts.JournalPath != "" {
			err = engine.Recover(eCtx, r.opts.JournalPath)
		}
		if err == nil && recoveryOnly {
			r.state.OnEvent(fortivpn.Event{Phase: fortivpn.PhaseDisconnected})
		} else if err == nil {
			_ = engine.Run(eCtx, cfg, r.state, engOpts...)
		} else {
			r.state.OnEvent(fortivpn.Event{Phase: fortivpn.PhaseDisconnected, Err: fortivpn.WrapError(fortivpn.CodeNetcfgFailed, "恢复网络配置失败", err)})
		}
		flushCtx, flushCancel := context.WithTimeout(context.Background(), shutdownFlushTimeout)
		r.state.FlushEvents(flushCtx)
		flushCancel()
	}(startData.Config)
}

func (r *sessionRunner) handleAnswer(conn *ipc.Conn, msg ipc.Envelope) {
	ans, err := ipc.DecodeStrict[ipc.AnswerData](msg.Data)
	if err != nil {
		_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: err.Error()})
		return
	}
	if err := r.state.DeliverAnswer(ans.PromptID, ans.Value, ans.Cancel); err != nil {
		_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID, Error: err.Error()})
		return
	}
	_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID})
}

func (r *sessionRunner) handleStop(conn *ipc.Conn, msg ipc.Envelope) bool {
	_ = conn.Send(ipc.TypeResult, msg.ID, ipc.ResultData{ID: msg.ID})
	r.lifecycleMu.Lock()
	r.stopRequested = true
	cancelFn := r.engineCancel
	r.lifecycleMu.Unlock()
	if cancelFn != nil {
		cancelFn()
		return false
	}
	r.cancelRun()
	_ = r.ln.Close()
	return true
}
