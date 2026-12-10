package vpn

import (
	"context"
	"errors"
	"os"
	"time"

	"tunnelkit/fortivpn"
	"tunnelkit/internal/profile"
)

// InUse 判断指定配置是否处于活动连接、连接握手中，或仍持有待清理的会话恢复记录。
func (s *Service) InUse(profileID string) bool {
	if profileID == "" {
		return false
	}
	s.mu.RLock()
	active := s.state.Active(profileID) || (s.inFlightProfileID == profileID && s.cancelConnect != nil)
	curProfileID := s.state.ProfileID
	s.mu.RUnlock()
	if active {
		return true
	}
	ticket, err := s.tickets.Load()
	if err == nil {
		return ticket.ProfileID == profileID
	}
	if !errors.Is(err, os.ErrNotExist) {
		return curProfileID == profileID
	}
	return false
}

// SyncSavedProfile 在配置保存或信任证书后同步名称，并在无待恢复会话时清除已过期的连接错误。
func (s *Service) SyncSavedProfile(p profile.Profile) {
	if p.ID == "" {
		return
	}
	pendingRecovery := s.hasPendingRecovery()
	s.updateState(nil, func(state *State) bool {
		if state.ProfileID != p.ID {
			return false
		}
		changed := false
		if p.Name != "" && state.ProfileName != p.Name {
			state.ProfileName = p.Name
			changed = true
		}
		if state.Status == StatusDisconnected && state.Error != nil && !pendingRecovery {
			state.Error = nil
			changed = true
		}
		return changed
	})
}

// ForgetProfile 在配置已删除且无待恢复会话时清理其残留的断开状态与错误记录。
func (s *Service) ForgetProfile(profileID string) {
	if profileID == "" || s.hasPendingRecovery() {
		return
	}
	s.updateState(nil, func(state *State) bool {
		if state.Status != StatusDisconnected || state.ProfileID != profileID {
			return false
		}
		*state = State{
			Status: StatusDisconnected,
			Phase:  fortivpn.PhaseDisconnected,
		}
		return true
	})
}

// MaintenanceOrClosing 判断 VPN 服务是否处于自更新维护或正在关闭状态。
func (s *Service) MaintenanceOrClosing() bool {
	s.mu.RLock()
	blocked := s.maintenance || s.closing
	s.mu.RUnlock()
	return blocked
}

// RunDisconnected 在独占操作门闩内先中止并断开任何活跃连接或待恢复会话，再执行 fn，
// 确保“断开 -> 替换配置”全程持有同一操作门闩，防止过渡间隙被托盘或快捷键并发发起新连接。
// 返回 disconnected 表示本次执行前确实存在并断开了活跃连接或待恢复会话。
func (s *Service) RunDisconnected(ctx context.Context, fn func() error) (disconnected bool, err error) {
	ctx, cancelTimeout := context.WithTimeout(ctx, 15*time.Second)
	defer cancelTimeout()

	s.mu.RLock()
	closing := s.closing
	maintenance := s.maintenance
	hadActive := s.state.Status != StatusDisconnected || s.cancelConnect != nil || s.conn != nil
	s.mu.RUnlock()
	if closing {
		return false, ErrClosed
	}
	if maintenance {
		return false, ErrMaintenance
	}

	if err := s.cancelInFlight(ctx); err != nil {
		return false, err
	}
	release, err := s.begin()
	if err != nil {
		return false, err
	}
	defer release()

	s.mu.RLock()
	needDisconnect := s.state.Status != StatusDisconnected || s.conn != nil
	s.mu.RUnlock()
	if !needDisconnect {
		needDisconnect = s.hasPendingRecovery()
	}

	if needDisconnect {
		if err := s.disconnectLocked(ctx); err != nil {
			return false, err
		}
		disconnected = true
	} else if hadActive {
		disconnected = true
	}
	if fn != nil {
		if err := fn(); err != nil {
			return disconnected, err
		}
	}
	return disconnected, nil
}

// SyncProfileList 在批量导入配置后同步断开状态中的配置名称，并清理已不存在配置的残留错误态。
func (s *Service) SyncProfileList(profiles []profile.Profile) {
	if s.hasPendingRecovery() {
		return
	}
	byID := make(map[string]profile.Profile, len(profiles))
	for _, p := range profiles {
		byID[p.ID] = p
	}
	s.updateState(nil, func(state *State) bool {
		if state.Status != StatusDisconnected || state.ProfileID == "" {
			return false
		}
		p, exists := byID[state.ProfileID]
		if !exists {
			*state = State{
				Status: StatusDisconnected,
				Phase:  fortivpn.PhaseDisconnected,
			}
			return true
		}
		if p.Name != "" && state.ProfileName != p.Name {
			state.ProfileName = p.Name
			return true
		}
		return false
	})
}

func (s *Service) hasPendingRecovery() bool {
	return s.tickets.HasPending()
}
