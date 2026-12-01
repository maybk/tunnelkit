package profile

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/storage"
)

var ErrNotFound = errors.New("未找到指定的连接配置")

// Store 管理连接配置的增删改查及应用偏好设置持久化，密码交由 secretVault 加密保存。
type Store struct {
	rootDir          string
	path             string
	settingsPath     string
	settingsRevision uint64
	secrets          *secretVault
	writeProfilesFn  func([]Profile) error
	mu               sync.Mutex
}

// NewStore 创建以 rootDir 为数据目录的配置仓库。
func NewStore(rootDir string) *Store {
	return &Store{
		rootDir:      rootDir,
		path:         storage.ProfilesPath(rootDir),
		settingsPath: storage.SettingsPath(rootDir),
		secrets:      newSecretVault(rootDir),
	}
}

// PrepareStorage 在应用启动时无感迁移旧版主密钥并收紧已存在数据目录、配置、设置与凭据文件的访问权限；
// 对尚未初始化的空目录不做任何写入。
func (s *Store) PrepareStorage() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.hasInitializedStorage() {
		if err := storage.RestrictPrivateDir(s.rootDir); err != nil {
			slog.Warn("收紧数据目录访问权限失败", "error", err)
		}
		if err := storage.MarkDataDirNoIndex(s.rootDir); err != nil {
			slog.Warn("标记数据目录免索引失败", "error", err)
		}
	}
	s.secrets.prepareStorage()
	tightenPrivateFileIfBroad(s.path, "配置文件")
	tightenPrivateFileIfBroad(s.settingsPath, "应用设置文件")
}

func (s *Store) hasInitializedStorage() bool {
	for _, p := range []string{s.path, s.settingsPath, s.secrets.secretsPath, s.secrets.sealer.KeyPath()} {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

func (s *Store) persistProfiles(profiles []Profile) error {
	if s.writeProfilesFn != nil {
		return s.writeProfilesFn(profiles)
	}
	return s.writeAll(profiles)
}

// List 返回所有已保存的连接配置。
func (s *Store) List() ([]Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	profiles, err := s.readAll()
	if err != nil {
		return nil, err
	}
	hasPwd, err := s.secrets.idSet()
	if err != nil {
		return nil, err
	}
	for i := range profiles {
		_, profiles[i].HasPassword = hasPwd[profiles[i].ID]
	}
	return profiles, nil
}

// GetWithPassword 返回配置及其解密后的密码，仅供建立连接时使用。
func (s *Store) GetWithPassword(id string) (Profile, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	profiles, err := s.readAll()
	if err != nil {
		return Profile{}, "", err
	}
	i := indexOf(profiles, id)
	if i < 0 {
		return Profile{}, "", ErrNotFound
	}
	p := profiles[i]
	if p.Auth == string(fortivpn.AuthSAML) {
		has, err := s.secrets.has(p.ID)
		if err != nil {
			return Profile{}, "", err
		}
		if !has {
			return p, "", nil
		}
	}
	password, err := s.secrets.load(p.ID)
	if err != nil {
		return Profile{}, "", wrapSecretError(fmt.Sprintf("读取“%s”的密码失败", p.Name), err, false)
	}
	p.HasPassword = true
	return p, password, nil
}

// Save 创建（ID 为空）或更新一个配置；更新时 Password 为空表示保留原密码。
func (s *Store) Save(in Input) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	profiles, err := s.readAll()
	if err != nil {
		return Profile{}, err
	}

	id := strings.TrimSpace(in.ID)
	existing := indexOf(profiles, id)
	if id != "" && existing < 0 {
		return Profile{}, ErrNotFound
	}

	hasSavedPwd, err := s.secrets.has(id)
	if err != nil {
		return Profile{}, err
	}
	hasSavedPwd = existing >= 0 && hasSavedPwd
	normalized, err := NormalizeAndValidate(in, hasSavedPwd)
	if err != nil {
		return Profile{}, err
	}
	if normalized.ID == "" {
		if normalized.ID, err = newID(); err != nil {
			return Profile{}, fmt.Errorf("生成配置 ID 失败: %w", err)
		}
	}

	var rollbackSecret func() error
	if normalized.Password != "" {
		var saveErr error
		rollbackSecret, saveErr = s.secrets.saveWithRollback(normalized.ID, normalized.Password)
		if saveErr != nil {
			if _, ok := errors.AsType[*secretAccessError](saveErr); ok {
				return Profile{}, saveErr
			}
			return Profile{}, fmt.Errorf("保存密码失败: %w", saveErr)
		}
		hasSavedPwd = true
	}

	item := Profile{
		ID:          normalized.ID,
		Name:        normalized.Name,
		Host:        normalized.Host,
		Port:        normalized.Port,
		Username:    normalized.Username,
		Realm:       normalized.Realm,
		TrustedCert: normalized.TrustedCert,
		Auth:        normalized.Auth,
		Routes:      normalized.Routes,
		ExtraRoutes: normalized.ExtraRoutes,
		DNS:         normalized.DNS,
		DNSDomains:  normalized.DNSDomains,
		Reconnect:   normalized.Reconnect,
		UserAgent:   normalized.UserAgent,
		LegacyTLS:   normalized.LegacyTLS,
		ClientCert:  normalized.ClientCert,
		ClientKey:   normalized.ClientKey,
		HasPassword: hasSavedPwd,
		UpdatedAt:   time.Now().Format(time.RFC3339),
	}
	if existing >= 0 {
		profiles[existing] = item
	} else {
		profiles = append(profiles, item)
	}

	if err := s.persistProfiles(profiles); err != nil {
		if rollbackSecret != nil {
			if rbErr := rollbackSecret(); rbErr != nil {
				return Profile{}, errors.Join(err, fmt.Errorf("恢复原密码失败: %w", rbErr))
			}
		}
		return Profile{}, err
	}
	_ = storage.MarkDataDirNoIndex(s.rootDir)
	return item, nil
}

// TrustCert 将网关证书 SHA-256 指纹写入指定配置。
func (s *Store) TrustCert(id, sha256 string) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	digest := strings.ToLower(strings.TrimSpace(sha256))
	if !IsValidCertDigest(digest) {
		return Profile{}, errors.New("证书指纹格式无效")
	}

	profiles, err := s.readAll()
	if err != nil {
		return Profile{}, err
	}
	i := indexOf(profiles, id)
	if i < 0 {
		return Profile{}, ErrNotFound
	}
	hasPassword, err := s.secrets.has(id)
	if err != nil {
		return Profile{}, err
	}
	profiles[i].TrustedCert = digest
	profiles[i].UpdatedAt = time.Now().Format(time.RFC3339)
	if err := s.writeAll(profiles); err != nil {
		return Profile{}, err
	}
	p := profiles[i]
	p.HasPassword = hasPassword
	return p, nil
}

// Delete 删除配置并同步清除其密码：先提交 profiles.json 移除条目，成功后再清理对应密文，
// 避免写盘失败时原密码已永久丢失。
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	profiles, err := s.readAll()
	if err != nil {
		return err
	}
	i := indexOf(profiles, id)
	if i < 0 {
		return ErrNotFound
	}
	remaining := make([]Profile, 0, len(profiles)-1)
	remaining = append(remaining, profiles[:i]...)
	remaining = append(remaining, profiles[i+1:]...)
	if err := s.persistProfiles(remaining); err != nil {
		return err
	}
	if err := s.secrets.remove(id); err != nil {
		slog.Warn("删除配置后清理密码条目失败", "profile", id, "error", err)
	}
	return nil
}

func indexOf(profiles []Profile, id string) int {
	if id == "" {
		return -1
	}
	for i := range profiles {
		if profiles[i].ID == id {
			return i
		}
	}
	return -1
}
