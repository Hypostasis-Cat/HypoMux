package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

const diagnosticTargetIPv4 = "223.5.5.5"

const diagnosticTargetIPv6 = "2400:3200::1"

type DiagnosticCheck struct {
	Key    string `json:"key"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
	Mode   string `json:"mode,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type DiagnosticResult struct {
	AdapterID      string            `json:"adapter_id"`
	Name           string            `json:"name"`
	Address        string            `json:"address"`
	SourceIPv6     string            `json:"source_ipv6"`
	IfIndex        int               `json:"if_index,omitempty"`
	IPv6IfIndex    int               `json:"ipv6_if_index,omitempty"`
	Status         string            `json:"status"`
	LossRate       int               `json:"loss_rate"` // -1 means no valid ICMP loss measurement.
	AvgLatencyMS   int               `json:"avg_latency_ms"`
	JitterMS       int               `json:"jitter_ms"`
	Sent           int               `json:"sent"`
	Received       int               `json:"received"`
	TargetIP       string            `json:"target_ip"`
	Note           string            `json:"note,omitempty"`
	BoundTCPOK     bool              `json:"bound_tcp_ok"`
	BoundTCPDetail string            `json:"bound_tcp_detail"`
	Checks         []DiagnosticCheck `json:"checks"`
	CompletedAt    time.Time         `json:"completed_at"`
}

type DiagnosticSnapshot struct {
	State       string             `json:"state"`
	RunID       string             `json:"run_id,omitempty"`
	TargetIP    string             `json:"target_ip"`
	StartedAt   time.Time          `json:"started_at,omitempty"`
	CompletedAt time.Time          `json:"completed_at,omitempty"`
	Total       int                `json:"total"`
	Completed   int                `json:"completed"`
	Results     []DiagnosticResult `json:"results"`
	Error       string             `json:"error,omitempty"`
}

type icmpProbeResult struct {
	Status       string
	LossRate     int
	AvgLatencyMS int
	JitterMS     int
	Sent         int
	Received     int
	Note         string
}

type diagnosticProbe interface {
	ICMP(context.Context, string, string) icmpProbeResult
	BoundEgress(context.Context, AdapterView) diagnosticEgressResult
}

type DiagnosticsService struct {
	transfers      localTransfers
	usage          *usageBook
	mu             sync.Mutex
	settings       *config.Store
	adapters       *AdapterService
	logs           *SupportLogStore
	probe          diagnosticProbe
	listAdapters   func() ([]AdapterView, error)
	cancel         context.CancelFunc
	natCancel      context.CancelFunc
	natAcquireIdle func(context.Context) (func(), error)
	detectNAT      func(context.Context, AdapterView, []NATServer) NATDetectionResult
	natServers     *natServerStore
	latest         DiagnosticSnapshot
	natLatest      NATDetectionResult
}

func NewDiagnosticsService(
	settings *config.Store,
	adapters *AdapterService,
	logs *SupportLogStore,
	engine *EngineService,
) *DiagnosticsService {
	service := &DiagnosticsService{
		settings: settings, adapters: adapters, logs: logs,
		probe:        newDiagnosticProbe(),
		detectNAT:    detectAdapterNAT,
		natServers:   newDefaultNATServerStore(),
		listAdapters: adapters.List,
		latest:       DiagnosticSnapshot{State: "idle", TargetIP: diagnosticTargetIPv4, Results: []DiagnosticResult{}},
		natLatest:    NATDetectionResult{State: "idle"},
	}
	if engine != nil {
		service.natAcquireIdle = engine.acquireIdle
		service.usage = &engine.usage
	}
	return service
}

func (s *DiagnosticsService) Latest() DiagnosticSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneDiagnosticSnapshot(s.latest)
}

func (s *DiagnosticsService) NATLatest() NATDetectionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.natLatest
}

func (s *DiagnosticsService) NATServers() NATServerSnapshot {
	return s.natServerStore().snapshot()
}

func (s *DiagnosticsService) SelectNATServer(id string) (NATServerSnapshot, error) {
	return s.natServerStore().selectServer(id)
}

func (s *DiagnosticsService) AddNATServer(name string, address string) (NATServerSnapshot, error) {
	return s.natServerStore().add(name, address)
}

func (s *DiagnosticsService) RemoveNATServer(id string) (NATServerSnapshot, error) {
	return s.natServerStore().remove(id)
}

func (s *DiagnosticsService) ResetNATServers() (NATServerSnapshot, error) {
	return s.natServerStore().reset()
}

func (s *DiagnosticsService) NATFirewallState() NATFirewallState {
	return currentNATFirewallState()
}

func (s *DiagnosticsService) AllowNATFirewallTraffic() (NATFirewallState, error) {
	return allowNATFirewallTraffic()
}

func (s *DiagnosticsService) natServerStore() *natServerStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.natServers == nil {
		s.natServers = newDefaultNATServerStore()
	}
	return s.natServers
}

var ErrNATBusy = errors.New("NAT 类型检测已在运行")

func (s *DiagnosticsService) RunNAT(adapterID string, serverID string) (NATDetectionResult, error) {
	return s.beginNAT(context.Background(), adapterID, serverID, nil)
}

// An external caller can only probe a pinned, selected IPv4 link. Never
// forward desktop-selected custom STUN targets to an external probe.
func (s *DiagnosticsService) RunApprovedNAT(ctx context.Context, adapterID string, plan ApprovedPlan) (NATDetectionResult, error) {
	return s.beginNAT(ctx, adapterID, "", &plan)
}

// Reserve a cancellable run before waiting for the lifecycle gate or scanning
// adapters. An immediate Cancel must also cover those two slow operations.
func (s *DiagnosticsService) beginNAT(parent context.Context, adapterID, serverID string, plan *ApprovedPlan) (NATDetectionResult, error) {
	s.mu.Lock()
	if s.natCancel != nil {
		s.mu.Unlock()
		return NATDetectionResult{}, ErrNATBusy
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	previous := s.natLatest
	s.natCancel = cancel
	s.natLatest = NATDetectionResult{State: "running", AdapterID: adapterID, StartedAt: time.Now()}
	s.mu.Unlock()

	result, err := s.runNAT(ctx, adapterID, serverID, plan)
	s.mu.Lock()
	// Serialize cancellation with publication. A stale detector result must
	// never turn a cancelled probe into a successful NAT classification.
	if ctx.Err() != nil {
		result = s.natLatest
		result.State, result.Detail, err = "cancelled", "NAT detection cancelled", nil
	}
	if err != nil {
		s.natLatest = previous
	} else {
		if result.AdapterID == "" {
			result.AdapterID, result.Name, result.Address = adapterID, s.natLatest.Name, s.natLatest.Address
		}
		if result.StartedAt.IsZero() {
			result.StartedAt = s.natLatest.StartedAt
		}
		if result.CompletedAt.IsZero() {
			result.CompletedAt = time.Now()
		}
		if result.DurationMS == 0 {
			result.DurationMS = result.CompletedAt.Sub(result.StartedAt).Milliseconds()
		}
		s.natLatest = result
	}
	s.natCancel = nil
	s.mu.Unlock()
	if err != nil {
		return NATDetectionResult{}, err
	}
	s.logs.RecordEvent("nat_detection", result.State, map[string]any{
		"adapter": result.Name, "source_ip": result.Address,
		"nat_type": result.NATType, "mapping": result.MappingBehavior,
		"filtering": result.FilteringBehavior, "public_endpoint": result.PublicEndpoint,
		"server": result.Server, "duration_ms": result.DurationMS, "detail": result.Detail,
	})
	return result, nil
}

func (s *DiagnosticsService) runNAT(ctx context.Context, adapterID, serverID string, plan *ApprovedPlan) (NATDetectionResult, error) {
	if s.natAcquireIdle != nil {
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		release, err := s.natAcquireIdle(wait)
		cancel()
		if err != nil {
			return NATDetectionResult{}, err
		}
		defer release()
	}
	if err := ctx.Err(); err != nil {
		return NATDetectionResult{}, err
	}
	servers := defaultNATServers()
	if plan == nil {
		var err error
		servers, err = s.natServerStore().selectedServers(serverID)
		if err != nil {
			return NATDetectionResult{}, err
		}
	}
	available, err := s.listAdapters()
	if err != nil {
		return NATDetectionResult{}, fmt.Errorf("扫描网络适配器失败：%w", err)
	}
	if plan != nil && !s.natPlanCurrent(plan, available) {
		return NATDetectionResult{}, config.ErrPlanChanged
	}
	for _, adapter := range available {
		if adapter.ID != adapterID || !adapter.Operational || adapter.Address == "" || (plan != nil && !adapter.Selected) {
			continue
		}
		s.mu.Lock()
		s.natLatest.Name, s.natLatest.Address = adapter.Name, adapter.Address
		s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return NATDetectionResult{}, err
		}
		detector := s.detectNAT
		if detector == nil {
			detector = detectAdapterNAT
		}
		result := detector(ctx, adapter, servers)
		// A probe can span several retries. Never attribute an earlier
		// binding to a replacement adapter or to a revoked approval.
		if plan != nil && ctx.Err() == nil {
			after, scanErr := s.listAdapters()
			if scanErr != nil || !s.natPlanCurrent(plan, after) {
				return NATDetectionResult{}, config.ErrPlanChanged
			}
		}
		return result, nil
	}
	return NATDetectionResult{}, errors.New("请选择一张拥有有效 IPv4 的活动网卡")
}

func (s *DiagnosticsService) natPlanCurrent(plan *ApprovedPlan, inventory []AdapterView) bool {
	prefs, rev := s.settings.ObserveWithRevisions()
	return !prefs.DisableExternalControl && !prefs.DisableCLINAT && rev.Automation == plan.Automation &&
		rev.SamePlan(plan.Revisions, prefs.Mode) && plan.Adapters.Matches(inventory)
}

func (s *DiagnosticsService) CancelNAT() NATDetectionResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.natCancel != nil {
		s.natCancel()
	}
	return s.natLatest
}

var ErrDiagnosticsBusy = errors.New("网络体检已在运行")

func (s *DiagnosticsService) Run(adapterIDs []string) (DiagnosticSnapshot, error) {
	return s.run(context.Background(), adapterIDs, nil)
}

// RunApproved binds a CLI probe to the caller's lifetime and the adapters
// actually shown at approval. A desktop run has its own cancellation handle.
func (s *DiagnosticsService) RunApproved(ctx context.Context, adapterIDs []string, plan ApprovedPlan) (DiagnosticSnapshot, error) {
	return s.run(ctx, adapterIDs, &plan)
}

func (s *DiagnosticsService) run(parent context.Context, adapterIDs []string, plan *ApprovedPlan) (DiagnosticSnapshot, error) {
	if err := parent.Err(); err != nil {
		return DiagnosticSnapshot{}, err
	}
	s.mu.Lock()
	if s.latest.State == "running" {
		s.mu.Unlock()
		return DiagnosticSnapshot{}, ErrDiagnosticsBusy
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.cancel = cancel
	// Reserve the run before adapter discovery, so concurrent callers cannot
	// replace each other's cancellation handle or results.
	started := time.Now()
	runID := fmt.Sprintf("diag-%x", started.UnixNano())
	s.latest = DiagnosticSnapshot{
		State: "running", RunID: runID, TargetIP: diagnosticTargetIPv4,
		StartedAt: started, Total: len(adapterIDs), Results: []DiagnosticResult{},
	}
	s.mu.Unlock()

	available, err := s.listAdapters()
	if ctx.Err() != nil {
		return s.completeRun("cancelled", "", false), nil
	}
	if err != nil {
		return s.failRun(fmt.Errorf("扫描网络适配器失败：%w", err))
	}
	wanted := make(map[string]struct{}, len(adapterIDs))
	for _, id := range adapterIDs {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	selected := make([]AdapterView, 0, len(wanted))
	for _, adapter := range available {
		if plan != nil && !adapter.Selected {
			continue
		}
		if _, ok := wanted[adapter.ID]; ok && adapter.Operational && (adapter.Address != "" || adapter.SourceIPv6 != "") {
			selected = append(selected, adapter)
		}
	}
	if plan != nil && (len(selected) != len(wanted) || !plan.Adapters.Matches(available)) {
		return s.failRun(config.ErrPlanChanged)
	}
	if len(selected) == 0 {
		return s.failRun(errors.New("请至少选择一张拥有有效 IPv4 或 IPv6 的活动网卡"))
	}

	targetIP := diagnosticTargetIPv4
	if !selectedAdaptersHaveIPv4(selected) {
		targetIP = diagnosticTargetIPv6
	}
	s.mu.Lock()
	s.latest.TargetIP = targetIP
	s.latest.Total = len(selected)
	s.mu.Unlock()

	names := make([]string, 0, len(selected))
	for _, adapter := range selected {
		names = append(names, adapter.Name)
	}
	logOwned := s.logs.Start("adapter-diagnostic", names, map[string]any{
		"target_ip":     targetIP,
		"adapter_count": len(selected),
	})
	s.logs.RecordEvent("adapter_diagnostic", "started", map[string]any{
		"run_id": runID, "adapters": names, "target_ip": targetIP,
	})

	for i, adapter := range selected {
		if plan != nil {
			if i > 0 {
				available, err = s.listAdapters()
			}
			current, rev := s.settings.ObserveWithRevisions()
			if err != nil || current.DisableExternalControl || current.DisableCLIProbe || rev.Automation != plan.Automation ||
				!rev.SamePlan(plan.Revisions, current.Mode) || !plan.Adapters.Matches(available) {
				return s.completeRun("cancelled", "", logOwned), config.ErrPlanChanged
			}
		}
		select {
		case <-ctx.Done():
			return s.completeRun("cancelled", "", logOwned), nil
		default:
		}
		result := s.runAdapter(ctx, adapter)
		if ctx.Err() != nil {
			return s.completeRun("cancelled", "", logOwned), nil
		}
		current, scanErr := s.listAdapters()
		if ctx.Err() != nil {
			return s.completeRun("cancelled", "", logOwned), nil
		}
		if scanErr != nil || !diagnosticAdapterUnchanged(adapter, current) {
			result.Status = "unverified"
			result.Checks = append(result.Checks, DiagnosticCheck{Key: "environment", Level: "warn", Detail: "体检期间网卡地址、接口或路由配置变化，或无法复查；本次结果仅供参考，请重新体检"})
		}
		s.mu.Lock()
		if s.latest.RunID == runID {
			s.latest.Results = append(s.latest.Results, result)
			s.latest.Completed = len(s.latest.Results)
		}
		s.mu.Unlock()
		s.logs.RecordEvent("adapter_diagnostic", "result", map[string]any{
			"adapter":   adapter.Name,
			"source_ip": result.Address,
			"target_ip": result.TargetIP,
			"status":    result.Status,
			"packets": map[string]any{
				"sent": result.Sent, "received": result.Received, "loss_rate": result.LossRate,
			},
			"latency_ms": map[string]any{
				"average": result.AvgLatencyMS, "jitter": result.JitterMS,
			},
			"bound_tcp":            result.BoundTCPDetail,
			"configuration_checks": result.Checks,
			"note":                 result.Note,
		})
	}
	return s.completeRun("completed", "", logOwned), nil
}

func (s *DiagnosticsService) Cancel() DiagnosticSnapshot {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return s.Latest()
}

func (s *DiagnosticsService) Logs() SupportLogSnapshot {
	return s.logs.Snapshot()
}

func (s *DiagnosticsService) ExportLogs() (string, error) {
	data, err := s.logs.Raw()
	if err != nil {
		return "", fmt.Errorf("读取诊断日志失败：%w", err)
	}
	return string(data), nil
}

func (s *DiagnosticsService) LogDirectory() (string, error) {
	path := s.logs.Directory()
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", err
	}
	return path, nil
}

// Start cancellation before the Agent waits for active operations. A link
// comparison may hold the engine lifecycle gate until this signal arrives.
// The returned channel closes after the file and quota book have been flushed.
func (s *DiagnosticsService) Shutdown() <-chan struct{} {
	s.mu.Lock()
	cancel := s.cancel
	natCancel := s.natCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if natCancel != nil {
		natCancel()
	}
	t := &s.transfers
	t.mu.Lock()
	defer t.mu.Unlock()
	t.draining = true
	if t.cancel != nil {
		t.cancel(errTransferInterrupted)
		t.status.State = "cancelling"
	}
	return t.done
}

func (s *DiagnosticsService) ResumeAfterFailedExit() {
	s.transfers.mu.Lock()
	s.transfers.draining = false
	s.transfers.mu.Unlock()
}

func (s *DiagnosticsService) runAdapter(ctx context.Context, adapter AdapterView) DiagnosticResult {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	source, target := adapter.Address, diagnosticTargetIPv4
	if source == "" && adapter.SourceIPv6 != "" {
		source, target = adapter.SourceIPv6, diagnosticTargetIPv6
	}
	var icmp icmpProbeResult
	var v4, v6 diagnosticEgressResult
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); icmp = s.probe.ICMP(ctx, source, target) }()
	if adapter.Address != "" {
		wg.Add(1)
		go func() { defer wg.Done(); v4 = s.probe.BoundEgress(ctx, adapter) }()
	}
	if adapter.SourceIPv6 != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ipv6 := adapter
			ipv6.Address = ""
			v6 = s.probe.BoundEgress(ctx, ipv6)
		}()
	}
	wg.Wait()
	tcpOK := v4.TCP || v6.TCP
	var details []string
	for _, detail := range []string{v4.Detail, v6.Detail} {
		if detail != "" {
			details = append(details, detail)
		}
	}
	result := DiagnosticResult{
		AdapterID: adapter.ID, Name: adapter.Name, Address: source, SourceIPv6: adapter.SourceIPv6,
		IfIndex: adapter.IfIndex, IPv6IfIndex: adapter.IPv6IfIndex,
		Status: icmp.Status, LossRate: icmp.LossRate,
		AvgLatencyMS: icmp.AvgLatencyMS, JitterMS: icmp.JitterMS,
		Sent: icmp.Sent, Received: icmp.Received, TargetIP: target,
		Note: icmp.Note, BoundTCPOK: tcpOK, BoundTCPDetail: strings.Join(details, " | "),
		CompletedAt: time.Now(),
	}
	// A finite probe cannot prove general unavailability. ICMP is quality
	// evidence only; a TCP accept alone may come from a local TUN stack.
	if v4.TLS || v6.TLS {
		result.Status = "available"
	} else if tcpOK || icmp.Received > 0 {
		result.Status = "limited"
	} else {
		result.Status = "unverified"
	}
	result.Checks = buildDiagnosticChecks(adapter, result)
	for _, family := range []struct {
		key, source string
		probe       diagnosticEgressResult
	}{
		{"ipv4_connectivity", adapter.Address, v4}, {"ipv6_connectivity", adapter.SourceIPv6, v6},
	} {
		if family.source == "" {
			continue
		}
		level := "warn"
		if family.probe.TLS {
			level = "pass"
		}
		result.Checks = append(result.Checks, DiagnosticCheck{Key: family.key, Level: level, Detail: family.probe.Detail, Reason: family.probe.Reason})
	}
	result.Checks = append(result.Checks, DiagnosticCheck{Key: "scope", Level: "info", Detail: "结果仅验证指定目标的接口绑定 TCP/TLS；不验证 DNS、所有网站或聚合转发。TUN/VPN/防火墙可能影响探测路径。ICMP 未回应率仅针对所示目标。"})
	return result
}

func diagnosticAdapterUnchanged(before AdapterView, current []AdapterView) bool {
	for _, after := range current {
		if after.ID != before.ID {
			continue
		}
		return after.Operational && before.Address == after.Address && before.SourceIPv6 == after.SourceIPv6 &&
			before.IfIndex == after.IfIndex && before.IPv6IfIndex == after.IPv6IfIndex &&
			before.Gateway == after.Gateway && before.IPv6Gateway == after.IPv6Gateway &&
			before.AutoMetric == after.AutoMetric && before.IPv6AutoMetric == after.IPv6AutoMetric &&
			// Wi-Fi rate changes can adjust automatic costs during an explicitly bound probe.
			(before.AutoMetric || before.Metric == after.Metric) && (before.IPv6AutoMetric || before.IPv6Metric == after.IPv6Metric) &&
			reflect.DeepEqual(before.DNSServers, after.DNSServers)
	}
	return false
}

func buildDiagnosticChecks(adapter AdapterView, result DiagnosticResult) []DiagnosticCheck {
	sourceLevel := "pass"
	var sources []string
	if adapter.Address != "" {
		sources = append(sources, fmt.Sprintf("%s · ifIndex %d", adapter.Address, adapter.IfIndex))
	}
	if adapter.SourceIPv6 != "" {
		sources = append(sources, fmt.Sprintf("%s · ifIndex %d", adapter.SourceIPv6, adapter.IPv6IfIndex))
	}
	sourceDetail := strings.Join(sources, " | ")
	if !result.BoundTCPOK {
		sourceLevel = "warn"
	}
	dns := ""
	for _, server := range adapter.DNSServers {
		if server == "" {
			continue
		}
		if dns != "" {
			dns += ", "
		}
		dns += server
	}
	metric, autoMetric, gateway := adapter.Metric, adapter.AutoMetric, adapter.Gateway
	if adapter.Address == "" && adapter.SourceIPv6 != "" {
		metric, autoMetric, gateway = adapter.IPv6Metric, adapter.IPv6AutoMetric, adapter.IPv6Gateway
	}
	metricLevel, metricDetail := "pass", fmt.Sprintf("%d", metric)
	if metric < 0 {
		metricLevel, metricDetail = "warn", ""
	}
	mode := "fixed"
	if autoMetric {
		mode = "auto"
	}
	return []DiagnosticCheck{
		{Key: "source_binding", Level: sourceLevel, Detail: sourceDetail},
		{Key: "gateway", Level: levelForValue(gateway), Detail: gateway},
		{Key: "dns", Level: levelForValue(dns), Detail: dns},
		{Key: "metric", Level: metricLevel, Detail: metricDetail, Mode: mode},
	}
}

func levelForValue(value string) string {
	if value == "" {
		return "warn"
	}
	return "pass"
}

func (s *DiagnosticsService) completeRun(state string, message string, logOwned bool) DiagnosticSnapshot {
	s.mu.Lock()
	s.latest.State = state
	s.latest.Error = message
	s.latest.CompletedAt = time.Now()
	s.cancel = nil
	snapshot := cloneDiagnosticSnapshot(s.latest)
	s.mu.Unlock()
	s.logs.RecordEvent("adapter_diagnostic", state, map[string]any{
		"run_id": snapshot.RunID, "completed": snapshot.Completed, "total": snapshot.Total,
	})
	if logOwned {
		s.logs.Finish("diagnostic_" + state)
	}
	return snapshot
}

func (s *DiagnosticsService) failRun(err error) (DiagnosticSnapshot, error) {
	s.mu.Lock()
	s.latest = DiagnosticSnapshot{
		State: "error", TargetIP: diagnosticTargetIPv4,
		CompletedAt: time.Now(), Error: err.Error(), Results: []DiagnosticResult{},
	}
	s.cancel = nil
	snapshot := cloneDiagnosticSnapshot(s.latest)
	s.mu.Unlock()
	return snapshot, err
}

func cloneDiagnosticSnapshot(value DiagnosticSnapshot) DiagnosticSnapshot {
	value.Results = append([]DiagnosticResult(nil), value.Results...)
	for index := range value.Results {
		value.Results[index].Checks = append([]DiagnosticCheck(nil), value.Results[index].Checks...)
	}
	return value
}
