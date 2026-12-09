// Package helperclient 负责三端按需提权启动或重新接管 tunnelkit-helper，
// 并提供类型安全的本地 IPC 客户端以执行 Start / Answer / Stop 与实时事件流订阅。
package helperclient

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"

	"tunnelkit/internal/credentials"
	"tunnelkit/internal/ipc"
	"tunnelkit/internal/storage"
)

const (
	ticketSchemaVersion = 1
	minTicketProtocol   = 2
	maxTicketFileBytes  = 16 << 10 // 16 KiB
)

// Ticket 保存跨 GUI 重启重新接入运行中 helper 所需的会话凭据（~/.tunnelkit/state/session.json）。
type Ticket struct {
	Protocol    int                `json:"protocol,omitzero"`
	Endpoint    string             `json:"endpoint"`
	Token       string             `json:"-"`
	SealedToken credentials.Sealed `json:"sealedToken"`
	PID         int                `json:"pid"`
	ProfileID   string             `json:"profileId"`
	ProfileName string             `json:"profileName"`
	StartedAt   string             `json:"startedAt"`
}

// TicketStore 负责加密持久化与清理 helper IPC 会话凭据。
type TicketStore struct {
	mu        sync.Mutex
	rootDir   string
	path      string
	sealer    *credentials.Sealer
	openFile  func(string) (storage.RegularFile, error)
	writeFile func(string, []byte) error
}

// NewTicketStore 创建会话凭据仓库。
func NewTicketStore(rootDir string) *TicketStore {
	return &TicketStore{
		rootDir: rootDir,
		path:    storage.TicketPath(rootDir),
		sealer:  credentials.New(rootDir),
	}
}

func (s *TicketStore) open(path string) (storage.RegularFile, error) {
	if s.openFile != nil {
		return s.openFile(path)
	}
	return storage.OpenRegularNoFollow(path)
}

func (s *TicketStore) write(path string, data []byte) error {
	if s.writeFile != nil {
		return s.writeFile(path, data)
	}
	return storage.WriteManagedFile(s.rootDir, path, data)
}

// HasPending 判断是否存在待接管或待清理的会话票据文件，不触发密钥初始化或密文解封。
func (s *TicketStore) HasPending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := os.Lstat(s.path)
	return !errors.Is(err, fs.ErrNotExist)
}

// Save 加密令牌并原子保存当前会话凭据。
func (s *TicketStore) Save(t Ticket) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(t)
}

func (s *TicketStore) saveLocked(t Ticket) error {
	if strings.TrimSpace(t.Endpoint) == "" || strings.TrimSpace(t.Token) == "" {
		return errors.New("invalid session ticket")
	}
	if t.Protocol == 0 {
		t.Protocol = ipc.ProtocolVersion
	}
	if t.Protocol < minTicketProtocol || t.Protocol > ipc.ProtocolVersion {
		return ErrProtocolMismatch
	}
	sealed, err := s.sealer.Encrypt(t.Token)
	if err != nil {
		return err
	}
	t.SealedToken = sealed
	data, err := storage.MarshalDocument(ticketSchemaVersion, t)
	if err != nil {
		return err
	}
	return s.write(s.path, append(data, '\n'))
}

// Load 只读加载并解密已保存的当前格式会话凭据。
func (s *TicketStore) Load() (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := s.readTicketBytes()
	if err != nil {
		return Ticket{}, err
	}
	t, err := s.decodeTicket(data)
	if err != nil {
		return Ticket{}, err
	}
	t.SealedToken = credentials.Sealed{}
	return t, nil
}

func (s *TicketStore) decodeTicket(data []byte) (Ticket, error) {
	if len(bytes.TrimSpace(storage.StripUTF8BOM(data))) == 0 {
		return Ticket{}, errors.New("empty session ticket")
	}
	payload, err := storage.DecodeDocument(data, ticketSchemaVersion)
	if err != nil {
		return Ticket{}, err
	}
	t, err := ipc.DecodeStrict[Ticket](payload)
	if err != nil {
		return Ticket{}, err
	}
	if t.Protocol < minTicketProtocol || t.Protocol > ipc.ProtocolVersion {
		return Ticket{}, ErrProtocolMismatch
	}
	if strings.TrimSpace(t.Endpoint) == "" || t.SealedToken.Nonce == "" || t.SealedToken.Ciphertext == "" {
		return Ticket{}, errors.New("invalid session ticket")
	}
	t.Token, err = s.sealer.Decrypt(t.SealedToken)
	if err != nil {
		return Ticket{}, err
	}
	if strings.TrimSpace(t.Token) == "" {
		return Ticket{}, errors.New("invalid session ticket")
	}
	return t, nil
}

// readTicketBytes 校验并有界读取常规会话票据文件，返回前确保关闭句柄，
// 避免 Windows 后续覆写或删除票据文件时因句柄残留报错。
func (s *TicketStore) readTicketBytes() ([]byte, error) {
	f, err := s.open(s.path)
	if err != nil {
		return nil, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
	}()
	data, _, err := storage.ReadOpenRegularFileBounded(f, maxTicketFileBytes)
	if err != nil {
		return nil, errors.New("invalid session ticket file")
	}
	closed = true
	if err := f.Close(); err != nil {
		return nil, err
	}
	return data, nil
}

// Clear 删除已保存的会话凭据。
func (s *TicketStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
