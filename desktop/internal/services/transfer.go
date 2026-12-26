package services

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type TransferRequest struct {
	URL            string   `json:"url"`
	Adapters       []string `json:"adapters"`
	Compare        bool     `json:"compare"`
	ProbeAlternate bool     `json:"probe_alternate,omitempty"`
}
type TransferRate struct {
	Name      string  `json:"name"`
	BPS       float64 `json:"bps"`
	Aggregate bool    `json:"aggregate"`
}
type TransferStatus struct {
	ComparisonID string         `json:"comparison_id,omitempty"`
	FastestID    string         `json:"fastest_id,omitempty"`
	State        string         `json:"state"`
	Compare      bool           `json:"compare"`
	Downloaded   int64          `json:"downloaded"`
	Resumed      int64          `json:"resumed,omitempty"`
	Handoffs     int            `json:"handoffs,omitempty"`
	ProbeLink    string         `json:"probe_link,omitempty"`
	Total        int64          `json:"total"`
	Single       bool           `json:"single"`
	File         string         `json:"file,omitempty"`
	Error        string         `json:"error,omitempty"`
	Results      []TransferRate `json:"results,omitempty"`
	Gain         *float64       `json:"gain,omitempty"`
}
type localTransfers struct {
	mu       sync.Mutex
	status   TransferStatus
	cancel   context.CancelCauseFunc
	paused   chan struct{}
	done     chan struct{}
	draining bool
}

const errTransferInterrupted transferError = "任务因程序退出或更新而中断"

func (t *localTransfers) update(fn func(*TransferStatus)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fn(&t.status)
}

func (s *DiagnosticsService) LocalTransferStatus() TransferStatus {
	t := &s.transfers
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}
func (s *DiagnosticsService) LocalTransferAction(action string) (TransferStatus, error) {
	t := &s.transfers
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel == nil {
		return t.status, nil
	}
	switch action {
	case "cancel":
		t.cancel(context.Canceled)
		t.status.State = "cancelling"
	case "pause":
		if t.status.State != "running" || t.status.Compare || t.status.Single {
			return t.status, errors.New("当前任务不支持暂停")
		}
		t.paused = make(chan struct{})
		t.status.State = "paused"
	case "resume":
		if t.status.State == "paused" {
			close(t.paused)
			t.paused = nil
			t.status.State = "running"
		}
	default:
		return t.status, errors.New("未知下载操作")
	}
	return t.status, nil
}
func (t *localTransfers) wait(ctx context.Context) error {
	for {
		t.mu.Lock()
		paused := t.paused
		t.mu.Unlock()
		if paused == nil {
			return ctx.Err()
		}
		select {
		case <-paused:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func transferAdapters(available []AdapterView, ids []string) ([]AdapterView, error) {
	if len(ids) < 1 || len(ids) > 4 {
		return nil, errors.New("请明确勾选 1 至 4 张网卡")
	}
	out := make([]AdapterView, 0, len(ids))
	for _, id := range ids {
		if id == "" || slices.ContainsFunc(out, func(a AdapterView) bool { return a.ID == id }) {
			return nil, errors.New("网卡选择重复或无效")
		}
		i := slices.IndexFunc(available, func(a AdapterView) bool { return a.ID == id && a.Allowed && a.Selected && a.Usable() })
		if i < 0 {
			return nil, errors.New("网卡已变化或未获准参与聚合，请刷新后重试")
		}
		out = append(out, available[i])
	}
	return out, nil
}

func (s *DiagnosticsService) StartLocalTransfer(req TransferRequest) (TransferStatus, error) {
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || len(req.URL) > 8192 || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Fragment != "" {
		return TransferStatus{}, errors.New("请输入不带登录信息的 HTTP(S) 直链")
	}
	if req.Compare && len(req.Adapters) < 2 {
		return TransferStatus{}, errors.New("对照需要至少两张网卡")
	}
	available, err := s.listAdapters()
	if err != nil {
		return TransferStatus{}, err
	}
	links, err := transferAdapters(available, req.Adapters)
	if err != nil {
		return TransferStatus{}, err
	}
	t := &s.transfers
	t.mu.Lock()
	defer t.mu.Unlock()
	// An admitted start may still have been enumerating adapters when the
	// Agent began draining. Check under the same lock as shutdown.
	if t.draining {
		return t.status, errTransferInterrupted
	}
	if t.cancel != nil {
		return t.status, errors.New("已有本地下载或对照正在进行")
	}
	timeout := 24 * time.Hour
	if req.Compare {
		timeout = 3 * time.Minute
	}
	deadline, stop := context.WithTimeout(context.Background(), timeout)
	ctx, cancel := context.WithCancelCause(deadline)
	t.status = TransferStatus{State: "running", Compare: req.Compare}
	if req.Compare {
		// Match a completed comparison to its initiating UI instance
		// without publishing the file URL or reusing it for a later job.
		t.status.ComparisonID = time.Now().UTC().Format(time.RFC3339Nano)
	}
	done := make(chan struct{})
	t.cancel, t.done = cancel, done
	go func() {
		defer close(done)
		defer stop()
		defer cancel(nil)
		runErr := s.runLocalTransfer(ctx, u, links, req)
		t.mu.Lock()
		defer t.mu.Unlock()
		t.cancel, t.done = nil, nil
		t.paused = nil
		switch {
		case runErr == nil:
			t.status.State = "done"
		case errors.Is(context.Cause(ctx), context.Canceled):
			t.status.State = "cancelled"
		case errors.Is(context.Cause(ctx), errTransferInterrupted):
			t.status.State, t.status.Error = "failed", string(errTransferInterrupted)
		default:
			t.status.State = "failed"
			// Never return errors from net/http verbatim: they may contain signed URLs.
			t.status.Error = "下载失败，请检查网卡、直链和磁盘空间"
			var problem transferError
			if errors.As(runErr, &problem) {
				t.status.Error = string(problem)
			}
			if ctx.Err() == context.DeadlineExceeded {
				t.status.Error = "操作超时"
			}
		}
	}()
	return t.status, nil
}

type transferError string

func (e transferError) Error() string { return string(e) }

func transferUsesIPv6(links []AdapterView) bool {
	return slices.ContainsFunc(links, func(a AdapterView) bool { return a.Address == "" || a.IfIndex <= 0 })
}

func transferClients(links []AdapterView) ([]*http.Client, error) {
	use6 := transferUsesIPv6(links)
	clients := make([]*http.Client, 0, len(links))
	for _, link := range links {
		network, source, index := "tcp4", link.Address, link.IfIndex
		if use6 {
			network, source, index = "tcp6", link.SourceIPv6, link.IPv6IfIndex
		}
		ip := net.ParseIP(source)
		if index <= 0 || ip == nil || (ip.To4() == nil) != use6 {
			return nil, transferError("所选网卡缺少共同的地址族或有效绑定")
		}
		dial := boundDiagnosticDial(network, ip, index)
		transport := &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: 8, MaxConnsPerHost: 8, IdleConnTimeout: 15 * time.Second, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
			DialContext: func(ctx context.Context, _ string, target string) (net.Conn, error) { return dial(ctx, target) }}
		clients = append(clients, &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
	}
	return clients, nil
}

func (s *DiagnosticsService) runLocalTransfer(ctx context.Context, u *url.URL, links []AdapterView, req TransferRequest) error {
	t := &s.transfers
	// A comparison must not cross an active TUN, race a start or train Core.
	if req.Compare && s.natAcquireIdle != nil {
		release, err := s.natAcquireIdle(ctx)
		if err != nil {
			return transferError("请停止聚合后再对照测速")
		}
		defer release()
	}
	clients, err := transferClients(links)
	if err != nil {
		return err
	}
	for _, c := range clients {
		defer c.CloseIdleConnections()
	}
	flush := s.meterTransfers(clients, links)
	defer flush()
	check := func() error {
		available, err := s.listAdapters()
		if err != nil {
			return err
		}
		for _, before := range links {
			if !slices.ContainsFunc(available, func(a AdapterView) bool {
				return a.ID == before.ID && a.Operational && a.Allowed && a.Selected && a.IfIndex == before.IfIndex && a.Address == before.Address && a.IPv6IfIndex == before.IPv6IfIndex && a.SourceIPv6 == before.SourceIPv6
			}) {
				return transferError("网卡绑定或权限发生变化，结果已作废")
			}
		}
		return ctx.Err()
	}
	job, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	probe, err := t.probeLinks(job, clients, u.String(), req.ProbeAlternate && !req.Compare)
	if err != nil {
		return err
	}
	defer probe.close()
	meta := probe.meta
	if err := check(); err != nil {
		return err
	}
	if req.Compare {
		return t.compareLinks(ctx, clients, links, meta, check)
	}
	if probe.triedAlternate {
		t.update(func(st *TransferStatus) { st.ProbeLink = links[probe.first].Name })
	}
	clients = probe.downloadClients(clients)
	if err := t.wait(ctx); err != nil {
		return err
	}
	dir, err := transferDirectory()
	if err != nil {
		return err
	}
	file, err := openCheckpoint(dir, meta)
	if err != nil {
		return err
	}
	part := file.Name()
	published := false
	defer func() {
		if !published {
			file.abort(context.Cause(ctx))
		}
	}()
	t.update(func(st *TransferStatus) { st.Total = meta.size; st.Single = meta.etag == "" })
	// Re-check binding identity while large downloads are running.
	go func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-job.Done():
				return
			case <-tick.C:
				if e := check(); e != nil {
					cancel(e)
					return
				}
			}
		}
	}()
	if err = t.wait(job); err != nil {
		return context.Cause(job)
	}
	if probe.full != nil {
		err = t.writeSingle(probe.full, meta, file)
	} else if meta.etag == "" {
		err = t.single(job, clients[0], meta, file)
	} else {
		err = t.ranges(job, clients, meta, file, meta.size, downloadBlock, true)
	}
	if context.Cause(job) != nil {
		return context.Cause(job)
	}
	if err != nil {
		return err
	}
	if err = t.wait(ctx); err != nil {
		return err
	}
	if err = check(); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	name := filepath.Base(u.Path)
	if !filepath.IsLocal(name) || strings.ContainsAny(name, "<>:\"/\\|?*") || len(name) > 120 || name == "." || strings.Trim(name, " .") != name || strings.ContainsAny(name, "\r\n\t\x00") {
		name = "download.bin"
	}
	output := filepath.Join(dir, name)
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = publishDownload(part, output); err != nil {
		return transferError("无法保存文件，请检查下载目录权限、同名文件和安全标记支持")
	}
	published = true
	if file.index != nil {
		file.index.Close()
		os.Remove(file.index.Name())
	}
	t.update(func(st *TransferStatus) { st.File = output })
	return nil
}
