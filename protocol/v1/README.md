# HypoMux engine protocol v1

The `engine.start` result includes `started_at`, the timestamp of the same
session reported by `engine.telemetry`. This additive field lets clients
preserve the session timer and history from the first successful start.
When using an older Core that omits it, wait for the first telemetry sample.

## Experimental adaptive scheduling

`engine.hello.scheduling_strategies` advertises `round-robin`, `weighted`,
`adaptive-throughput`, `elastic-throughput`, and [`latency-first`](../../docs/architecture/latency-first.md).
The optional strategy list is separate from the RPC methods in `capabilities`.
Missing strategy support means legacy boolean scheduling only.

Both `engine.start` and `engine.scheduling` accept optional `strategy`. If omitted,
`weighted: true` means weighted and false means round-robin. An explicit strategy
is authoritative; unknown values fail validation. Returned scheduling configuration
includes the strategy and a normalized `weighted` flag for rollback. Clients must
check support before requesting `adaptive-throughput`, `elastic-throughput`, or `latency-first`.

Adaptive TCP scheduling starts with uniform rotation, then slowly adjusts shares
using sustained observations and sufficient natural connection arrivals. Half of
the budget remains uniformly allocated across eligible adapters; share changes
are bounded to five percentage points per five valid samples. Marked aggregate
throughput drops trigger uniform rotation and a 30-second cooldown. The heuristic
does not estimate physical capacity or establish causality of speed changes.

`engine.telemetry.scheduling.strategy` retains the requested strategy;
`effective_tcp_strategy` is `adaptive-throughput` only while adjusting shares,
otherwise `round-robin`. States include `warming-up`, `insufficient-demand`,
`balanced`, `adapting` and `throughput-guard`. Per-link `allocation_share` is a new-connection
share, not a bandwidth guarantee. UDP follows its own adaptive observations. Existing TCP connections keep their
original binding. Decision counters and observed rates remain available.

The opt-in `elastic-throughput` strategy estimates delivery per active TCP stream
and reserves a slot on each natural arrival. It uses the adaptive fallback when
evidence is stale, constrained or blocked. During `elastic-warmup`, `elastic-resume` and
`elastic-refill`, `allocation_share` is omitted because the next decision is
load dependent. Per-link `active_downloads` includes pending dials. The
`elastic-alternative` counter records differences from the adaptive candidate.

TCP link telemetry may also include `activity`. Its `downloading` count covers
open streams that delivered at least 8 KiB in the last sample, including
streams outside the full scheduling pool. `pending` counts outstanding dials.
Both counts drop on close. `standby` gives the reason a link is outside the
ordinary new-connection pool (`busy`, `backup`, `quota`, or `unavailable`).
Target-specific retries can use a standby route within its quota. No target
share is shown for standby links or when fewer than two links are eligible.

On two unrestricted elastic links, `activity.no_reply` indicates a temporary
reduction in new connections to a specific service while the other link is
still delivering to it. The `elastic-no-reply` counter records redirected
reservations. No target identifiers are published. Two independent wins by
a delayed TCP handshake to the same native IP and port may shorten the next
delay. A cancelled race does not count as a timeout.

## Optional local policies

Check `engine.hello.local_policy` before using the following extensions.
An absent policy leaves startup defaults unchanged. The desktop maps stable
adapter IDs to current Core names before sending `engine.start.local_policy`.

- `game_mode` defaults to false and also requires `engine.hello.game_mode`.
  It applies at startup to shared-pool UDP except destination ports 53 and
  443. These flows use latency selection and evidence-based failover.
  The selected strategy continues to govern TCP and the remaining UDP ports.
  Direct and explicit NIC channels keep their routes. The policy uses ports
  and does not identify processes or inspect game payloads.
  An `engine.scheduling` update preserves this setting until the next start.
  With `latency-first` selected, all pool traffic still uses latency selection.
  `scheduling.game_mode` indicates the active override. `udp_strategy` continues
  to describe ordinary UDP. Each adapter with open optimized flows reports
  `game_udp` counts by the evidence used at creation. `target` counts destination
  probes, `reference` counts reference estimates and `fallback` counts choices
  without comparable samples. These are flow counts, not latency measurements.
  Game mode alone does not publish probe targets or add TCP targets to the
  probe list. Active flows retain their binding across strategy changes.
- `disable_startup` defaults to false. With elastic TCP and two eligible
  adapters, the first transfers to the same endpoint can inform up to four
  initial placements. Some arrivals can wait within a shared 200 ms budget.
  Setting this field disables startup sampling and the new refill adjustments.
  It does not change `reuse_recent` or migrate an existing connection.
- `reference_mbps` on each link is an optional integer estimate of typical
  download throughput in decimal Mbps (0 or absent means unknown, up to
  1,000,000). Two always-participating links with a gap of at least 4×
  qualify for a first-stream check. The faster estimate gets one initial
  connection. Later placements require actual payload evidence. These
  estimates do not impose limits or override routing, quotas or health.
- `reuse_recent` defaults to false. When enabled for elastic TCP, a large
  recent throughput disparity can steer up to four new reservations after a
  short idle gap on the same two bindings. The last active burst must be
  within one minute. Estimates stay in process memory. A speed reversal may
  leave those initial connections on the slower path until they finish.
- `links` maps each configured adapter name to a role (`always`, `busy`,
  `backup`), daily and monthly soft limits in MiB (`daily_mib`, `monthly_mib`)
  and initial `day_bytes` and `month_bytes`. A zero limit is unlimited.
  Roles govern the aggregation pool. Limits also apply to explicit NIC channels.
  New connections are gated while existing transfers can finish.
  Ordinary admission of a `busy` link requires sustained load with interleaved
  download progress on multiple streams. Sequential transfers in the same
  sample and overlapping idle connections do not establish parallel demand.
- `sticky` lists exact proxy hostnames that prefer the last successful eligible
  binding for 15 minutes. IP literals cannot establish hostname affinity.
- `limits` maps provisioned TUN TCP application classes to `download_kib` and
  `upload_kib` rates. The SOCKS class tag identifies a shared queue in the
  local relay. It is never a security credential. Manual and subscribed rules
  retain priority. Matching aggregated TCP flows also receive the rate class.
  Direct, rejected and pinned routes bypass application limits. An explicit
  application allowlist may select aggregation for otherwise unmatched traffic
  under a direct default. Reject and pinned defaults cannot be overridden.
- A rate-only `engine.scheduling` request carries `app_limits` with changed
  provisioned classes. It returns the previous rates for rollback. A separate
  `quota_exhausted` notice contains `started_at`, a local YYYY-MM-DD `date`,
  and `links` mapping names to `day` or `month`. This only closes admission.
  Core rejects stale sessions, unconfigured periods and mixed requests.
  Per-adapter telemetry acknowledges the exclusion in `quota`. The Agent
  retries on a later sample if measured direct downloads spent the balance.

See [design and implementation scope](../../docs/architecture/adaptive-scheduling-implementation.md).

## TCP admission telemetry

Under the existing `adaptive_health` feature, `ipv4_health` and `ipv6_health`
can each carry an optional `tcp` object. Its `phase` is `observing`,
`limited`, `paused`, or `probing`. Only new TCP connections on that family
are affected. An absent object carries no TCP restriction. `health_state`
retains its whole-adapter meaning. A successful UDP send cannot restore TCP.

`failures` counts comparable failed requests, `rounds` groups their dial
starts over 500 ms, and `target_groups` saturates at two. `reason` reports
the last evidence category. `retry_at` is an optional UTC deadline to
allow another attempt, without guaranteeing recovery. Consumers should
ignore unknown reasons and keep working without these optional fields.

The optional `health_changes` array replays up to 32 recent transitions.
Deduplicate by `started_at` and increasing `sequence`. A gap means some
changes are no longer buffered. Entries identify the adapter, family,
scope (`transport` is `tcp`, `binding`, or `interface`), change timestamp,
phase (including `normal`), reason and available evidence counters. No
target is included. This is additive v1 telemetry with no new commands.

## Optional Steam CDN optimization

`engine.start.steam_cdn_enabled` defaults to false in both `proxy` and
`tun_tcp_pool` modes. `engine.telemetry.steam_cdn` reports the runtime state,
verified per-adapter candidates, observed rates, replacements and dial fallbacks.

Check `engine.hello.capabilities` for `steam_cdn.configure` before using it.
Its optional `enabled` boolean changes the running pool; `reset: true` clears
learning. Omit `enabled` and use `reset: false` for a read-only snapshot.
Disabling cancels discovery and clears learning; existing streams continue.
With no pool, it returns an inactive empty snapshot and does not start an engine.
Preference persistence belongs to the desktop. DNS results additionally expose
optional `addresses` while retaining the existing `address` field semantics.

See [implementation plan and validation](../../docs/steam-cdn-optimization.md).

This directory is the language-neutral contract shared by the Go engine and
the production Wails desktop client.

- `manifest.json` records the advertised methods, events, lifecycle states,
  error codes, and operational semantics.
- `fixtures/messages.json` contains canonical wire-message examples.

The fixture `message` objects are complete JSONL payloads without the trailing
newline. Fixture metadata such as `name`, `kind`, and `method` is not sent on
the wire.

Protocol v1 is additive. Existing fields keep their name, JSON type, and
meaning for the lifetime of v1. New optional fields, methods, events, and
error codes may be added. Removing a field, changing its type or meaning, or
changing lifecycle ordering requires a newly negotiated protocol version.

Timestamps are UTC RFC 3339 values. Durations are integer milliseconds and
byte counters are non-negative integers. Clients must use `engine.hello`
capabilities instead of assuming every v1 engine implements every method.

`engine.hello.modes` currently advertises `proxy` and `tun_tcp_pool`. The
latter is a named-channel local SOCKS pool. Clients must inspect the additive
`engine.hello.mode_features` map before assuming a mode supports a particular
transport. The current TUN pool reports `tcp_connect` and `udp_associate`.
Both proxy modes report `ipv6_egress` when additive adapter fields
`source_ipv6` and `ipv6_if_index` are supported. Live TUN activation remains
gated on development orchestration. Both modes report `adaptive_health` when
their schedulers share continuous adapter health, and ordinary `proxy` also
reports `domain_quarantine`. TUN does not claim domain awareness because
sing-box resolves its destinations before forwarding literal IP targets.

`managed_tun_lifecycle` indicates the two-phase TUN transaction. Clients first
prepare `tun_tcp_pool`, generate configuration from the returned endpoints,
then call `tun.activate`. The host validates configuration before network
mutation and owns the exact sing-box process tree. `tun.status` is
read-only and `tun.deactivate` is safe to retry.

Before applying system proxy settings, the Agent checks the running state,
mode and returned loopback addresses against the requested HTTP and SOCKS
ports. For `tun_tcp_pool`, channel names match the plan and each channel
gets a distinct, nonzero local port. A mismatched reply triggers rollback.

`engine.stop` attempts TUN deactivation first, then releases DNS exemptions
and the proxy pool even if another cleanup step failed. A cleanup failure
returns `stop_failed`. The optional top-level `engine.status` result field
`cleanup_pending: true` indicates that a failed Core still owns resources.
Clients can retry `engine.stop` to release the remaining resources. A stop
on an already stopped Core succeeds with `accepted: false`. A failed
`host.shutdown` returns the stop error and leaves the control channel open
for retry. It acknowledges shutdown only after cleanup succeeds.

The installed service always uses its pinned sing-box path and digest. An
asserted `tun.activate.executable` may identify the application-local copy
used for UAC fallback. A Core without an installed digest requires the path
to match its bundled executable.

Before activation, a privileged Core verifies `config_sha256` and, when
present, `ipv4_fallback_sha256` against bounded snapshots of the desktop's
`runtime/sing-box.json` and `runtime/sing-box-ipv4.json`. Both must match
the Core's field allowlist. The desktop supplies cache flags only. Core
selects the per-account cache in protected storage, encodes the validated
plan and verifies the resulting digest before sing-box checks or runs it.
Live rule sets are local source files under `runtime/rule-sets/` with
compiler-generated tags and filenames. Authorization failures return
`security_policy_rejected` before changing the prepared pool or WFP.
Upgrade the desktop and Core together. These checks add no RPC fields.

`dns.resolve` and `dns.status` are available while either `proxy` or
`tun_tcp_pool` is running. In TUN mode they are the authoritative
selected-adapter DNS preflight used to build the sing-box upstream plan; the
channel listeners still accept only already-resolved IP destinations.

The additive `engine.start.dns.dot_servers` field accepts up to 16
`tls://hostname[:port]` URLs. Policy `dot` requires at least one URL and uses
certificate-verified DNS over TLS, defaulting to port 853, without plaintext
fallback or compatibility restarts. Resolver-hostname bootstrap uses
source-bound traditional DNS; NAT64 discovery retains network DNS.
`dns.status` adds `dot_endpoints`,
`dot_successes`, and `dot_failures`; successful `dns.resolve` results report
transport `dot` and `server` as `hostname@IP:port` (IPv6 IPs are bracketed).

Both modes advertise `dns_priority` in `engine.hello.mode_features`. Under
`engine.start.dns`, `sequential` tries encrypted endpoints one at a time
within the lookup deadline. The default races batches of two. `custom_first`
places configured traditional servers before interface servers. Built-in
fallbacks remain last. Both flags default to false. They do not change the
selected egress or enable plaintext fallback under a strict policy.
`dns.status` reports `sequential` and `preferred_legacy_count`, the length of
the prefix of `legacy_servers` that precedes interface DNS. Missing means zero.

### Live aggregation scheduling

`engine.scheduling` accepts `{weighted: boolean, adapters: Adapter[]}` while the
engine is running. The complete pool must contain 1–64 distinct valid adapters,
each with a weight of 1–100. The result is the previous scheduling configuration,
which the desktop can submit to roll back a failed settings save. Retrying sets
the same pool but returns the configuration immediately preceding that attempt.
Listeners, TUN, established TCP connections and UDP flows are retained. New
aggregation flows use the new pool; explicit NIC channels retain their bindings.
A NIC can join the pool even if it was not selected at startup. This does not
create new explicit NIC routing channels or change the TUN IPv6/DNS topology.
Clients must check the `engine.scheduling` capability before live updates.

With the `pool_suspend` mode feature, `suspended: true` retains the last
nonempty pool but pauses new aggregation flows while all devices are offline.
The previous configuration includes the suspension state for rollback.
Sending a valid pool with the flag false or absent resumes scheduling.
Pinned channels keep their original bindings. Adapter telemetry may include
`last_pool_flow_at`, the start time of the newest aggregation flow that has
received data. A pinned channel or an older stream cannot confirm a rejoin.

### Live domain quarantine updates

`domain_quarantine.update` accepts `{expiry?: boolean, clear?: boolean,
remove?: [{adapter, domain}]}` and returns `{applied: boolean}`, which is false
when no engine has been started. Every `remove` item needs an adapter and a
domain. All fields apply to the current run only and are safe to retry.

`expiry` switches the automatic-expiry policy without a restart. Disabling it
makes confirmed quarantines permanent; enabling it limits them to the normal
30-minute lifetime from that moment. While expiry is disabled, a successful
connection no longer ends a confirmed quarantine, so it lasts until `remove` or
`clear`. `engine.telemetry` reports the current policy as
`domain_isolation_expiry`. Clients must check the `domain_quarantine.update`
capability before live updates.
