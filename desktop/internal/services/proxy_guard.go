package services

import "context"

// All guard changes are serialized by the lifecycle gate. A callback from
// an older session must never be able to release its replacement.
type proxyGuard interface {
	Done() <-chan struct{}
	Dismiss()
	Restore() (string, error)
}

func (s *EngineService) restoreOwnedProxy() error {
	var notice string
	var err error
	if g := s.recovery.guard; g != nil {
		notice, err = g.Restore()
		if err == nil {
			s.recovery.guard = nil
		}
	} else if retry := s.recovery.retryProxyStartup; retry != nil {
		notice, err = retry()
		if err == nil {
			s.recovery.retryProxyStartup = nil
		}
	} else {
		// Stopping an idle, TUN or manual proxy session owns no Windows
		// settings. Never try to recover a different session's journal.
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if notice != "" {
		s.recovery.notice = notice
	}
	s.recovery.protectionNotice = ""
	return err
}

func (s *EngineService) watchProxyGuard(guard proxyGuard, rearm func() (proxyGuard, error)) {
	select {
	case <-guard.Done():
		guard.Dismiss()
	case <-s.client.Done():
		return
	}
	if err := s.acquireLifecycle(context.Background()); err != nil {
		return
	}
	defer s.releaseLifecycle()
	s.mu.Lock()
	active := !s.closing && s.runtimeProxy != nil && s.runtimeProxy.SystemProxyTakeover
	s.mu.Unlock()
	if s.recovery.guard != guard || !active {
		return
	}

	// Allow one replacement per claim. A permanently broken helper must
	// never cause a launch loop or leave Windows pointed at an unguarded port.
	if rearm != nil {
		if next, err := rearm(); err == nil {
			s.recovery.guard = next
			s.mu.Lock()
			s.recovery.protectionNotice = "提示：系统代理恢复助手意外退出，已重新启用保护。"
			s.mu.Unlock()
			go s.watchProxyGuard(next, nil)
			return
		}
	}
	err := s.restoreOwnedProxy()
	s.mu.Lock()
	if err != nil {
		s.recovery.pending = "系统代理保护中断，撤销接管失败：" + err.Error()
	} else {
		s.runtimeProxy.SystemProxyTakeover = false
		s.recovery.protectionNotice = "提示：无法维持系统代理恢复保护，已撤销接管。本地代理端口仍可用。"
		if notice := s.recovery.proxyNotice(); notice != "" {
			s.recovery.protectionNotice = notice
		}
	}
	s.mu.Unlock()
	if s.logs != nil {
		s.logs.RecordEvent("system_proxy", "guard_lost", map[string]any{"restore_error": errorText(err)})
	}
}
