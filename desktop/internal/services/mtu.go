package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

type MTUInfo struct {
	AdapterID string `json:"adapter_id"`
	GUID      string `json:"guid"`
	IfIndex   int    `json:"if_index"`
	Address   string `json:"address"`
	Current   int    `json:"current"`
	Original  int    `json:"original,omitempty"`
}

type MTUResult struct {
	MTUInfo
	Target      string    `json:"target"`
	Recommended int       `json:"recommended"`
	AtLimit     bool      `json:"at_limit"`
	TestedAt    time.Time `json:"tested_at"`
}

type MTUService struct {
	mu       sync.Mutex   // reservations and results only, never held during Windows calls
	configMu sync.RWMutex // keep Current from reading a partially applied change
	changing bool
	engine   *EngineService
	path     string
	result   *MTUResult
	cancel   context.CancelFunc
}

func NewMTUService(engine *EngineService, settings *config.Store) *MTUService {
	return &MTUService{engine: engine, path: filepath.Join(filepath.Dir(settings.ConfigPath()), "mtu-originals.json")}
}

func (s *MTUService) originals() (map[string]int, error) {
	values := map[string]int{}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return values, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("读取 MTU 恢复记录失败：%w", err)
	}
	if values == nil {
		return nil, errors.New("MTU 恢复记录为空，已保留原文件")
	}
	return values, nil
}

func (s *MTUService) saveOriginal(guid string, value int) error {
	values, err := s.originals()
	if err != nil {
		return err
	}
	if values[guid] != 0 {
		return nil
	}
	values[guid] = value
	return s.writeOriginals(values)
}

func (s *MTUService) clearOriginal(guid string) error {
	values, err := s.originals()
	if err != nil {
		return err
	}
	delete(values, guid)
	return s.writeOriginals(values)
}

func (s *MTUService) writeOriginals(values map[string]int) error {
	data, err := json.Marshal(values)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(s.path), "mtu-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), s.path)
}

func (s *MTUService) read(ctx context.Context, id string) (MTUInfo, error) {
	info, err := readMTU(ctx, id)
	if err != nil {
		return info, err
	}
	values, err := s.originals()
	if err != nil {
		return info, err
	}
	info.Original = values[info.GUID]
	return info, nil
}

func (s *MTUService) Current(id string) (MTUInfo, error) {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.read(ctx, id)
}

func (s *MTUService) stopped(ctx context.Context) (func(), error) {
	return s.engine.acquireIdle(ctx)
}

func (s *MTUService) Detect(id, target string) (MTUResult, error) {
	ip := net.ParseIP(target)
	if ip == nil || ip.To4() == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLoopback() || ip.Equal(net.IPv4bcast) {
		return MTUResult{}, errors.New("请输入有效的单播 IPv4 目标地址")
	}
	return s.runDetection(func(ctx context.Context) (MTUResult, error) {
		return s.measure(ctx, id, ip.String())
	})
}

func (s *MTUService) runDetection(measure func(context.Context) (MTUResult, error)) (MTUResult, error) {
	s.mu.Lock()
	if s.changing {
		s.mu.Unlock()
		return MTUResult{}, errors.New("正在修改 MTU，请稍后重试")
	}
	if s.cancel != nil {
		s.mu.Unlock()
		return MTUResult{}, errors.New("MTU 检测已在运行")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	s.cancel = cancel
	s.result = nil
	s.mu.Unlock()

	result, err := measure(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel = nil
	if ctx.Err() != nil {
		return MTUResult{}, ctx.Err()
	}
	if err != nil {
		return MTUResult{}, err
	}
	s.result = &result
	return result, nil
}

func (s *MTUService) measure(ctx context.Context, id, target string) (MTUResult, error) {
	release, err := s.stopped(ctx)
	if err != nil {
		return MTUResult{}, err
	}
	defer release()
	info, err := s.read(ctx, id)
	if err != nil {
		return MTUResult{}, err
	}
	if info.Address == target {
		return MTUResult{}, errors.New("目标地址不能是所选网卡自身")
	}
	value, err := findMTU(ctx, info.Current, func(ctx context.Context, size int) (bool, error) { return probeMTU(ctx, info.Address, target, size) })
	if err != nil {
		return MTUResult{}, err
	}
	// A changed address or interface invalidates the entire measurement.
	after, err := readMTU(ctx, id)
	if err != nil {
		return MTUResult{}, err
	}
	if after.GUID != info.GUID || after.Address != info.Address || after.Current != info.Current || after.IfIndex != info.IfIndex {
		return MTUResult{}, errors.New("检测期间网卡配置已变化，请重新检测")
	}
	return MTUResult{MTUInfo: info, Target: target, Recommended: value, AtLimit: value == info.Current, TestedAt: time.Now()}, nil
}

func (s *MTUService) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

// Only an explicit packet-too-big response narrows the search. Loss is unknown,
// never evidence that a packet needs fragmentation. Include IPv4 + ICMP headers.
func findMTU(ctx context.Context, ceiling int, probe func(context.Context, int) (bool, error)) (int, error) {
	if ceiling < 576 || ceiling > 65535 {
		return 0, errors.New("当前 IPv4 MTU 超出支持范围（576–65535）")
	}
	check := func(size int) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return probe(ctx, size)
	}
	ok, err := check(576)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("最小探测包仍需分片，无法给出推荐值")
	}
	low, high := 576, ceiling
	for low < high {
		mid := (low + high + 1) / 2
		ok, err = check(mid)
		if err != nil {
			return 0, err
		}
		if ok {
			low = mid
		} else {
			high = mid - 1
		}
	}
	for i := 0; i < 3; i++ {
		ok, err = check(low)
		if err != nil {
			return 0, err
		}
		if !ok {
			return 0, errors.New("复测结果不一致，请稍后重试")
		}
	}
	return low, nil
}

func (s *MTUService) Apply(id string) (MTUInfo, error) { return s.change(id, false) }

func (s *MTUService) Restore(id string) (MTUInfo, error) { return s.change(id, true) }

func (s *MTUService) change(id string, restore bool) (MTUInfo, error) {
	s.mu.Lock()
	if s.cancel != nil || s.changing {
		s.mu.Unlock()
		return MTUInfo{}, errors.New("请等待当前 MTU 操作完成")
	}
	s.changing = true
	recommendation := s.result
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.changing = false
		s.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	release, err := s.stopped(ctx)
	if err != nil {
		return MTUInfo{}, err
	}
	defer release()
	s.configMu.Lock()
	defer s.configMu.Unlock()
	info, err := s.read(ctx, id)
	if err != nil {
		return info, err
	}
	value := info.Original
	if !restore {
		r := recommendation
		if r == nil || r.AdapterID != id || r.GUID != info.GUID || r.Address != info.Address || r.IfIndex != info.IfIndex || r.Current != info.Current || time.Since(r.TestedAt) > 5*time.Minute {
			return info, errors.New("检测结果已失效，请重新检测")
		}
		value = r.Recommended
	}
	if value < 576 || value > 65535 {
		return info, errors.New("没有有效的 MTU 恢复记录或检测结果")
	}
	if value == info.Current {
		if restore {
			if err := s.clearOriginal(info.GUID); err != nil {
				return info, err
			}
			info.Original = 0
		}
		return info, nil
	}
	hello, err := s.engine.client.EnsureElevated(ctx)
	if err != nil {
		return info, err
	}
	if !slices.Contains(hello.Capabilities, "mtu.set") {
		return info, errors.New("请更新 Core 后再修改 MTU")
	}
	if !restore {
		if err = s.saveOriginal(info.GUID, info.Current); err != nil {
			return info, fmt.Errorf("保存原 MTU 失败，未执行修改：%w", err)
		}
	}
	var ignored map[string]any
	err = s.engine.client.Request(ctx, "mtu.set", map[string]any{"if_index": info.IfIndex, "guid": info.GUID, "expected": info.Current, "value": value}, &ignored)
	s.mu.Lock()
	s.result = nil
	s.mu.Unlock()
	if err != nil {
		return info, fmt.Errorf("修改未确认，请刷新当前值；原值已保留，可重试恢复：%w", err)
	}
	updated, err := s.read(ctx, id)
	if err != nil {
		return info, err
	}
	if updated.GUID != info.GUID || updated.Current != value {
		return updated, errors.New("修改后配置发生变化，请刷新并检查网卡；恢复记录已保留")
	}
	if restore {
		if err := s.clearOriginal(info.GUID); err != nil {
			return updated, fmt.Errorf("MTU 已恢复，但清理恢复记录失败：%w", err)
		}
		updated.Original = 0
	}
	return updated, nil
}
