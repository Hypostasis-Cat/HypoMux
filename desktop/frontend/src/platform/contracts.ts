// JSON payloads shared with the Agent. This file deliberately has no dependency
// on Wails bindings or Go service instances. Times are encoded as RFC 3339.
export type GatewayTransport = "auto" | "tcp" | "quic" | "split";
export interface GatewayProfile {
  version: 1 | 2 | 3;
  endpoint: string;
  target: string;
  certificate: string;
}
export interface GatewayNIC { if_index: number; source_ipv4: string; name: string }
export type GatewayAdapter = Omit<GatewayNIC, "name"> & { transport: GatewayTransport };
export type GatewayBondingMode = "auto" | "speed" | "latency" | "redundant" | "failover";
export type GatewaySelection = "fixed" | "smart" | "failover";
export interface GatewayPolicy {
  bonding_mode?: GatewayBondingMode;
  server_selection?: GatewaySelection;
  fallback_ids?: string[];
}
export interface GatewayServer extends GatewayPolicy {
  id: string;
  exit_id: string;
  name?: string;
  profile: GatewayProfile;
  adapters: GatewayAdapter[];
  error?: "profile";
}
export type GatewayRequest =
  | { action: "inspect" }
  | { action: "identity"; profile: GatewayProfile }
  | { action: "verify"; profile: GatewayProfile; adapters: GatewayAdapter[] }
  | ({ action: "save"; profile: GatewayProfile; adapters: GatewayAdapter[]; revision: string; server_id?: string; name?: string } & GatewayPolicy)
  | { action: "rename"; server_id: string; name: string; revision: string }
  | { action: "clear_fallbacks"; server_id: string; revision: string }
  | { action: "delete"; server_id: string; revision: string };
export interface GatewayReply {
  state: "ok" | "error";
  error?: string;
  revision?: string;
  inventory?: GatewayNIC[];
  servers?: GatewayServer[];
  profile?: GatewayProfile;
  device?: string;
  adapters?: GatewayAdapter[];
  exit_id?: string;
  paths?: { if_index: number; transport: "tcp" | "quic" | ""; rtt_ms: number; kbps: number; quic_ready?: boolean }[];
}

export type MultipathMode = "independent" | "shared" | "paired" | "proxy";
export type MultipathScheduler = "adaptive" | "eta" | "balanced";
export interface MultipathRequest {
  mode: MultipathMode;
  scheduler: MultipathScheduler;
  exit_id?: string;
  target?: string;
}

export interface MultipathResult {
  direction: "download" | "upload";
  mbps: number;
  bytes: number;
  max_gap_ms: number;
  paths: { bytes: number; rtt_ms: number }[];
  adaptive?: {
    state: "unknown" | "independent" | "shared" | "limited" | "single";
    strategy: "multi" | "primary" | "single";
    primary: number;
    rounds: number;
    single_mbps: number;
    joint_mbps: number;
  };
}

export interface MultipathStatus extends Partial<MultipathRequest> {
  state: "idle" | "running" | "completed" | "listening" | "error";
  plan_path?: string;
  error?: string;
  result?: MultipathResult;
  expires_at?: string;
  proxy?: { address: string; user: string; password: string };
}

export interface TransferStatus {
  comparison_id?: string;
  fastest_id?: string;
  resumed?: number;
  handoffs?: number;
  probe_link?: string;
  state: string;
  compare: boolean;
  downloaded: number;
  total: number;
  single: boolean;
  file?: string;
  error?: string;
  results?: {name: string; bps: number; aggregate: boolean}[];
  gain?: number;
}

export interface AdapterRuntime {
  game_udp?: { target: number; reference: number; fallback: number };
  quota?: string;
  scheduling?: {
    active_downloads: number;
    allocation_share?: number;
    sample_age_ms: number;
    activity?: { downloading: number; pending: number; standby?: string; no_reply?: boolean };
  };
  id: string;
  download_bps: number;
  upload_bps: number;
  connections: number;
  bytes_down: number;
  bytes_up: number;
  health_state: string;
  cooldown_until?: string;
  ipv4_health?: FamilyRuntimeHealth;
  ipv6_health?: FamilyRuntimeHealth;
}

export interface AdapterView {
  id: string;
  name: string;
  description: string;
  address: string;
  prefix_length: number;
  source_ipv6?: string;
  if_index: number;
  ipv6_if_index?: number;
  gateway?: string;
  ipv6_gateway?: string;
  ipv6_metric?: number;
  ipv6_automatic_metric?: boolean;
  dns_servers: string[] | null;
  metric: number;
  automatic_metric: boolean;
  selected: boolean;
  allowed?: boolean;
  weight: number;
  kind: string;
  operational: boolean;
  is_virtual?: boolean;
}

export interface LocalLink { id: string; reference_mbps?: number; role: "always" | "busy" | "backup"; daily_mib?: number; monthly_mib?: number }
export interface LinkUsage { day_bytes: number; month_bytes: number }
export interface LocalApp { process: string; domain?: string; port?: number; download_kib?: number; upload_kib?: number }
export interface LocalPolicy {
  apps?: LocalApp[];
  links?: LocalLink[];
  sticky?: string[];
  only_apps?: boolean;
  disable_startup?: boolean;
  reuse_recent?: boolean;
  game_mode?: boolean;
}

export interface CompleteAppSettings {
  local_policy?: LocalPolicy;
  default_outbound?: string;
  steam_cdn_enabled?: boolean;
  mode: string;
  language: "zh" | "en";
  proxy_rate_source?: Exclude<RateSource, "tun">;
  tun_rate_source?: RateSource;
  update_channel?: "stable" | "preview";
  socks_port: number;
  http_port: number;
  system_proxy_takeover: boolean;
  strategy?: string;
  weighted: boolean;
  strict_route: boolean;
  tun_stack: string;
  wfp_compatibility_state?: WFPCompatibilityState;
  force_tun_connectivity_bypass: boolean;
  blocked_domain_bypass: boolean;
  blocked_domain_expiry: boolean;
  close_to_tray: boolean;
  disable_external_control?: boolean;
  disable_cli_network?: boolean;
  disable_cli_configure?: boolean;
  disable_cli_probe?: boolean;
  disable_cli_nat?: boolean;
  disable_cli_hotspot?: boolean;
  hide_virtual_adapters?: boolean;
  autostart: boolean;
  auto_start_engine: boolean;
  auto_connect_wifi?: boolean;
  dns_server: string;
  dns_servers?: string[];
  doh_servers?: string[];
  dot_servers?: string[];
  dns_sequential?: boolean;
  dns_custom_first?: boolean;
  dns_policy: string;
  dns_egress_mode: string;
  dns_adapter_id?: string;
  allowed_adapter_ids?: string[];
  selected_adapter_ids: string[] | null;
  adapter_weights: { [_ in string]?: number } | null;
}

export interface DiagnosticCheck {
  key: string;
  level: string;
  detail: string;
  mode?: string;
  reason?: string;
}

export interface DiagnosticResult {
  adapter_id: string;
  name: string;
  address: string;
  source_ipv6?: string;
  if_index?: number;
  ipv6_if_index?: number;
  status: string;
  /** -1 means no valid ICMP loss measurement. */
  loss_rate: number;
  avg_latency_ms: number;
  jitter_ms: number;
  sent: number;
  received: number;
  target_ip: string;
  note?: string;
  bound_tcp_ok: boolean;
  bound_tcp_detail: string;
  checks: DiagnosticCheck[] | null;
  completed_at: string;
}

export interface DiagnosticSnapshot {
  state: string;
  run_id?: string;
  target_ip: string;
  started_at?: string;
  completed_at?: string;
  total: number;
  completed: number;
  results: DiagnosticResult[] | null;
  error?: string;
}

export type ProxySettings = Pick<CompleteAppSettings, "http_port" | "socks_port" | "system_proxy_takeover">;

export type BindingRefresh = "ipv4" | "ipv6" | "dns" | "selection" | "adapter" | "waiting" | "retry";

export type RateSource = "aggregate" | "tun" | "nic";
export type ByteRates = { download_bps: number; upload_bps: number };
export type NICRates = { total?: ByteRates; links: Record<string, ByteRates> };

export interface GatewayLivePath {
  exit_id: string;
  server_id?: string;
  if_index: number;
  state: "idle" | "connecting" | "active" | "degraded" | "offline" | "stale";
  // The gateway reports payload rates in bits per second.
  up_bps: number;
  down_bps: number;
  rtt_ms: number;
  tcp: number;
  udp: number;
  sampled_at: string;
}

export interface EngineSnapshot {
  gateway_paths?: GatewayLivePath[];
  game_mode?: boolean;
  scheduling_state?: string;
  effective_tcp_strategy?: string;
  effective_udp_strategy?: string;
  elastic_alternatives?: number;
  binding_refresh?: BindingRefresh;
  link_recoveries?: { name: string; phase: "waiting" | "recovering" | "restored" }[];
  cleanup_pending?: boolean;
  active_proxy?: ProxySettings;
  started_at?: string;
  stale?: boolean;
  phase: string;
  mode: string;
  strategy?: string;
  weighted: boolean;
  reason?: string;
  core_connected: boolean;
  core_version?: string;
  core_elevated: boolean;
  rate_source?: RateSource;
  nic?: NICRates;
  tun?: ByteRates;
  download_bps: number;
  upload_bps: number;
  connections: number;
  session_bytes: number;
  tcp_profile?: string;
  ipv4_only_fallback?: boolean;
  adapters: AdapterRuntime[] | null;
  sampled_at: string;
}

export interface TCPPathStatus {
  phase: string;
  reason: string;
  rounds: number;
  failures: number;
  target_groups: number;
  retry_at?: string;
}

export interface FamilyRuntimeHealth {
  tcp?: TCPPathStatus;
  cooldown_until?: string;
  state: string;
  successes: number;
  failures: number;
  consecutive_failures: number;
}

export interface Outbound {
  id: string;
  label: string;
  target?: string;
}

export interface RoutingBatchItem {
  input: string;
  status: string;
  rule: RoutingRule;
  message?: string;
  existing_outbound?: string;
}

export interface RoutingBatchPreview {
  items: RoutingBatchItem[] | null;
  add_count: number;
  duplicate_count: number;
  conflict_count: number;
  invalid_count: number;
}

export interface RoutingRule {
  disabled?: boolean;
  priority?: number;
  match_type: string;
  value: string;
  outbound: string;
  remote_target?: string;
}

export interface RoutingDraft {
  match_order?: string[] | null;
  rules: RoutingRule[] | null;
  outbounds: Outbound[] | null;
}

export type ProxyCheck = { status: "ok" | "unreachable" | "auth" | "refused" | "relay" | "tls" | "failed" | "no_reply" | "skipped" | "unsupported" | "disabled"; ms: number };
export type ProxyReport = { port: ProxyCheck; tcp: ProxyCheck; udp: ProxyCheck };

export interface ProxyServer {
  id: string;
  name: string;
  protocol: "socks5" | "http";
  tcp_only?: boolean;
  address: string;
  port: number;
  username?: string;
  has_password?: boolean;
  process?: string;
}

export type ProxyEdit = (Omit<ProxyServer, "has_password"> & { password?: string; delete?: false })
  | { id: string; delete: true };

export interface RoutingSnapshot extends RoutingDraft {
  proxies?: ProxyServer[];
  revision: string;
  published?: boolean;
  restart_required: boolean;
  restart_reason?: string;
}

export interface RoutingValidation {
  valid: boolean;
  rule: RoutingRule;
  message?: string;
  duplicate: boolean;
}

export interface RunningProcess {
  name: string;
  icon?: string;
}

export interface SupportLogSession {
  id: string;
  started_at: string;
  ended_at?: string;
  mode: string;
  adapters: string[] | null;
  reason?: string;
  bytes: number;
  text: string;
}

export interface SupportLogSnapshot {
  path: string;
  max_sessions: number;
  max_bytes: number;
  sessions: SupportLogSession[] | null;
}

export interface TunPreflightIssue {
  code: string;
  level: string;
  title: string;
  detail: string;
}

export interface TunPreflightSnapshot {
  confirmation_id?: string;
  ready: boolean;
  checked_at: string;
  selected_adapter_ids: string[] | null;
  host_elevated: boolean;
  privilege_broker_available: boolean;
  engine_available: boolean;
  sing_box_available: boolean;
  wfp_ready: boolean;
  wfp_detail?: string;
  strict_route_requested: boolean;
  effective_strict_route: boolean;
  foreign_tun?: string;
  shared_gateway_risks: string[] | null;
  network_risks: string[] | null;
  issues: TunPreflightIssue[] | null;
}

export interface WFPCompatibilityState {
  status?: string;
  fingerprint?: string;
  detail?: string;
}

export interface TrafficPoint {
  at: string;
  nic?: NICRates;
  tun?: ByteRates;
  download_bps: number;
  upload_bps: number;
  links: Record<string, number>;
}

export interface AgentView {
  agent_id?: string;
  sequence: number;
  snapshot: EngineSnapshot;
  /** Number of points to retain from the end of the requested view. Absent on older Agents. */
  history_keep?: number;
  history?: TrafficPoint[];
}

export type MTUInfo = { adapter_id: string; guid: string; if_index: number; address: string; current: number; original?: number };
export type MTUResult = MTUInfo & { target: string; recommended: number; at_limit: boolean; tested_at: string };

// One subscribed domain-category list (issue #62): a whole category routed to a
// single outbound instead of typing its domains one by one.
export type RuleSetSnapshot = {
  revision: string;
  sets: RuleSet[];
  cache_issues?: Record<string, string>;
  pending_restart?: string[];
  pinned_outbounds?: Record<string, string>;
};

export type RuleSetLookup = {
  target: string;
  outbound: string;
  manual?: string;
  winner?: string;
  matches: {id: string; name: string; kind: string; value: string; outbound: string; priority: number}[];
};

export type RuleSetEntries = { entries: { kind: string; value: string }[]; total: number; downloaded: boolean };

export type RuleSet = {
  id: string;
  name: string;
  url: string;
  outbound: string;
  priority?: number;
  disabled?: boolean;
  pending_download?: boolean;
  manual_first?: boolean;
  interval_hours?: number;
  checked_at?: number;
  last_success_at?: number;
  updated_at?: number;
  etag?: string;
  last_modified?: string;
  content_sha256?: string;
  format?: string;
  entry_count?: number;
  ignored_count?: number;
  last_error?: string;
};

export type SteamRegion = { cell: number; name?: string; samples: number; runs: number; median_mbps: number; seen: string };
export type SteamRegionReport = {
  state: "unavailable" | "learning" | "ready";
  latest: number; latest_at: string; target: number;
  regions: SteamRegion[]; history?: SteamRegion[];
};

export type SteamCDNStatus = {
 region_supported?: boolean; region_target?: number; region_switches?: number;
 region?: SteamRegionReport;
 runtime_state?: "offline" | "unsupported" | "stopped" | "disabled" | "running";
 speed_probe_bytes?: number; speed_probe_limit?: number;
 core_version?: string; core_commit?: string; configured_mode?: string;
 accounting_version?: number; started_at?: string; sampled_at?: string; switched_bytes?: number; original_bytes?: number; transfer_failures?: number;
 stage_counts?: Record<string,number>; effective_replacements?: number;
 recognized?: number;
 diagnostics?: Array<{domain: string; adapter: string; ip: string; stage: string; at: string}>;
 available: boolean; enabled: boolean; probing: number; replacements: number; fallbacks: number;
 entries: Array<{region_cell?: number; probe_bps?: number; probed_at?: string; admission_reason?: string; source?: string; evaluated_at?: string; switched_bytes?: number; original_bytes?: number; switched_bps?: number; switched_active?: number; transfer_failures?: number; decision_reason?: string; validated?: boolean; preferred?: boolean; total_bps?: number; active_connections?: number; successful_connections?: number; effective_bytes?: number; adapter: string; domain: string; port: string; ip: string; download_bps: number; samples: number; selections: number; cooldown_until: string; expires_at: string}>;
};

export type HotspotConfig = { ssid: string; password: string; band: "auto" | "2.4" | "5"; adapter_id?: string; compatibility_mode?: boolean };
export type HotspotAdapter = { id: string; name: string; description: string; status: string; upstream: boolean };
export type HotspotStatus = {
  session_id?: string;
  hotspot_adapter?: string;
  hotspot_adapter_id?: string;
  configured_band?: string; band_fallback?: string;
  compatibility_mode?: boolean; configured_auth?: "system" | "wpa2";
  transmit_link_mbps?: number; receive_link_mbps?: number;
  devices?: Array<{ mac: string; hosts: string[] }>;
  devices_available?: boolean; updated_at?: string;
  idle_timeout?: string; stop_reason?: string;
  state: "stopped" | "starting" | "running" | "stopping" | "failed";
  ssid: string; band: string; clients: number; shared_adapter: string;
  sharing_verified: boolean; cleanup_complete?: boolean; hotspot_off_confirmed?: boolean; configuration_restored?: boolean; cleanup_error?: string; ready: boolean; message?: string; diagnostics?: string; gateway_address?: string;
};

export type BlockedDomainEntry = {
  adapter: string;
  domain: string;
  expires_at: string;
  remaining_seconds: number;
  permanent: boolean;
};

export type BlockedDomainSnapshot = {
  enabled: boolean;
  use_expiry: boolean;
  entries: BlockedDomainEntry[];
};

export type ReleaseInfo = {
  tag_name: string;
  name: string;
  notes: string;
  page_url: string;
  installer_urls: string[];
  installer_name: string;
  installer_size: number;
  installer_digest: string;
};

export type UpdateCheckResult = {
  current_version: string;
  available: boolean;
  release: ReleaseInfo;
};

export type UpdateProgress = {
  state: "idle" | "starting" | "downloading" | "verifying" | "ready" | "installing" | "failed";
  downloaded: number;
  total: number;
  message?: string;
};

export type WFPRepairResult = {
  elevated: boolean;
  bfe_running: boolean;
  engine_ready: boolean;
  repair_attempted: boolean;
  repaired: boolean;
  detail?: string;
};

export type ConnectionView = {
  id: number;
  process?: string;
  protocol: string;
  client?: string;
  target?: string;
  domain?: string;
  remote_ip?: string;
  remote_port?: string;
  adapter?: string;
  outbound: string;
  outbound_detail?: string;
  proxy_name?: string;
  started_at: string;
  bytes_up: number;
  bytes_down: number;
};

export type ConnectionListSnapshot = {
  phase: string;
  mode: string;
  sampled_at: string;
  connections: ConnectionView[];
};

export type ConfigMigrationStatus = {
  legacy_found: boolean;
  applied: boolean;
  close_behavior_migrated?: boolean;
  legacy_path: string;
  backup_path?: string;
  message: string;
};

export type NATDetectionResult = {
  state: "idle" | "running" | "completed" | "inconclusive" | "cancelled";
  adapter_id?: string;
  name?: string;
  address?: string;
  nat_type?: "direct" | "full_cone" | "restricted_cone" | "port_restricted_cone" | "symmetric" | "unknown" | "inconclusive";
  mapping_behavior?: "direct" | "endpoint_independent" | "address_dependent" | "address_port_dependent" | "inconclusive";
  filtering_behavior?: "direct" | "endpoint_independent" | "address_dependent" | "address_port_dependent" | "inconclusive";
  public_endpoint?: string;
  server?: string;
  detail?: string;
  host_firewall_limited?: boolean;
  attempts?: NATProbeAttempt[];
  duration_ms?: number;
  started_at?: string;
  completed_at?: string;
};

export type NATFirewallState = {
  supported: boolean;
  enabled: boolean;
  allowed: boolean;
  detail?: string;
};

export type NATProbeAttempt = {
  server: string;
  resolved?: string;
  code: "success" | "timeout" | "unsupported" | "fake_ip" | "resolve_failed" | "invalid_response" | "network_error" | "host_firewall";
  detail: string;
  duration_ms: number;
};

export type NATServer = {
  id: string;
  name: string;
  address: string;
  built_in: boolean;
};

export type NATServerSnapshot = {
  selected_id: string;
  servers: NATServer[];
};
