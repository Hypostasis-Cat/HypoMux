package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Only the desktop composition root supplies a write-only credential
// protector. Routing can neither open stored passwords nor select a provider.
func (s Routing) WithProxySealer(seal func(routing.ProxySpec, string) (string, error)) *Routing {
	s.sealPassword = seal
	return &s
}

// Password is write-only. Leaving it blank preserves a credential only
// for the same account on the exact same endpoint.
type ProxyEdit struct {
	routing.ProxySpec
	Password string `json:"password,omitempty"`
	Delete   bool   `json:"delete,omitempty"`
}

func (s *Routing) SaveProxy(edit ProxyEdit, revision string) (routing.Snapshot, error) {
	state := s.settings.Routing()
	if routingRevision(state) != revision {
		return routing.Snapshot{}, config.ErrRoutingChanged
	}
	index := slices.IndexFunc(state.Proxies, func(p routing.ProxyServer) bool { return p.ID == edit.ID })
	if edit.ID != "" && index < 0 {
		return routing.Snapshot{}, config.ErrRoutingChanged
	}
	if edit.Delete {
		if index < 0 {
			return routing.Snapshot{}, errors.New("请指定要删除的代理")
		}
		if routing.ProxyID(state.DefaultOutbound) == edit.ID {
			return routing.Snapshot{}, errors.New("全局默认规则正在使用该代理，请先在「设置 → 高级网络」中更换或取消默认代理")
		}
		state.Proxies = slices.Delete(state.Proxies, index, index+1)
	} else {
		p, err := s.proxyFromEdit(edit, state, index)
		if err != nil {
			return routing.Snapshot{}, err
		}
		if index < 0 {
			state.Proxies = append(state.Proxies, p)
		} else {
			state.Proxies[index] = p
		}
	}
	if err := routing.ValidateProxies(routing.ProxyBindings(state.Rules, state.DefaultOutbound), state.Proxies); err != nil {
		return routing.Snapshot{}, err
	}
	inventory, err := s.adapters.List()
	if err != nil {
		return routing.Snapshot{}, err
	}
	published, err := publish(context.Background(), s.settings, s.publisher, &state, nil)
	if err != nil {
		return routing.Snapshot{}, err
	}
	snap := s.snapshot(state, inventory)
	snap.Published = published
	return snap, nil
}

// Only establish TCP to the explicitly entered local/LAN endpoint. Never
// transmit stored credentials or send a probe through a third-party site.
func CheckProxyPort(address string, port int) (int64, error) {
	endpoint, err := routing.ProxyAddress(address, port)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	c, err := net.DialTimeout("tcp", endpoint.String(), 3*time.Second)
	if err != nil {
		return 0, errors.New("无法连接代理端口，请检查地址、端口及监听设置")
	}
	defer c.Close()
	return time.Since(start).Milliseconds(), nil
}

// Resolve a draft without saving it. Reuse credentials only when the
// endpoint and account match the stored record exactly.
func (s *Routing) ProxyForProbe(edit ProxyEdit) (routing.ProxyServer, error) {
	if edit.Delete {
		return routing.ProxyServer{}, errors.New("不能检测待删除的代理")
	}
	state := s.settings.Routing()
	index := slices.IndexFunc(state.Proxies, func(p routing.ProxyServer) bool { return p.ID == edit.ID })
	if edit.ID != "" && index < 0 {
		return routing.ProxyServer{}, config.ErrRoutingChanged
	}
	if edit.Name == "" {
		edit.Name = "检测"
	}
	return s.proxyFromEdit(edit, state, index)
}

func (s *Routing) proxyFromEdit(edit ProxyEdit, state config.RoutingState, index int) (routing.ProxyServer, error) {
	if edit.ID == "" {
		var id [12]byte
		rand.Read(id[:])
		edit.ID = hex.EncodeToString(id[:])
	}
	spec, err := edit.Normalize()
	if err != nil {
		return routing.ProxyServer{}, err
	}
	p := routing.ProxyServer{ProxySpec: spec}
	switch {
	case edit.Password != "":
		if spec.Username == "" {
			return routing.ProxyServer{}, errors.New("使用代理密码时请填写用户名")
		}
		if s.sealPassword == nil {
			return routing.ProxyServer{}, errors.New("当前环境无法保护代理密码")
		}
		p.PasswordBlob, err = s.sealPassword(spec, edit.Password)
		if err != nil {
			return routing.ProxyServer{}, err
		}
	case spec.Username != "":
		if index < 0 {
			return routing.ProxyServer{}, errors.New("请填写代理密码")
		}
		old := state.Proxies[index]
		if old.Username != spec.Username || old.Address != spec.Address || old.Port != spec.Port || old.Protocol != spec.Protocol || old.PasswordBlob == "" {
			return routing.ProxyServer{}, errors.New("代理地址、协议或用户名变更，请重新输入密码")
		}
		p.PasswordBlob = old.PasswordBlob
	}
	return p, nil
}
