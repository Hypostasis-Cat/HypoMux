import { useEffect, useRef, useState } from "react";
import { validTarget } from "./multipath";
import type { GatewayPolicy, GatewayServer } from "../platform/services";
import { appServices, type GatewayAdapter, type GatewayNIC, type GatewayProfile, type GatewayReply, type GatewayRequest } from "../platform/services";

export type GatewayStage = "welcome" | "deploy" | "import" | "approve" | "configure";
export type Setup = ReturnType<typeof useGatewaySetup>;

export function parseProfile(value: string): GatewayProfile | undefined {
  if (value.length > 8192 || value.includes("PRIVATE KEY")) return;
  try {
    const p = JSON.parse(value);
    if (p && Object.keys(p).length === 4 && typeof p.endpoint === "string"
      && typeof p.target === "string" && typeof p.certificate === "string" && p.certificate.length <= 4096
      && p.certificate.startsWith("-----BEGIN CERTIFICATE-----") && p.certificate.trimEnd().endsWith("-----END CERTIFICATE-----")
      && validTarget(p.endpoint) && Number(p.endpoint.split(":")[1]) >= 1024
      && ((p.version === 3 && p.target === "dual") || (p.version === 2 && p.target === "public") ||
        (p.version === 1 && validTarget(p.target) && p.endpoint.split(":")[0] !== p.target.split(":")[0]))) {
      return { version: p.version, endpoint: p.endpoint, target: p.target, certificate: p.certificate };
    }
  } catch { /* The editor may still contain a partial paste. */ }
}

function match(a: GatewayAdapter, b: GatewayNIC | GatewayAdapter) {
  return a.if_index === b.if_index && a.source_ipv4 === b.source_ipv4;
}

// Omit defaults for legacy Agents. Keep array order as the failover priority.
function policyOf(policy?: GatewayPolicy): GatewayPolicy {
  return {
    ...(policy?.bonding_mode && policy.bonding_mode !== "auto" ? { bonding_mode: policy.bonding_mode } : {}),
    ...(policy?.server_selection && policy.server_selection !== "fixed"
      ? { server_selection: policy.server_selection, fallback_ids: policy.fallback_ids ?? [] } : {}),
  };
}

// A missing field preserves the saved value. Explicitly reset only options
// which were previously non-default, so older Agents still accept normal edits.
function policyUpdate(next: GatewayPolicy, previous?: GatewayServer): GatewayPolicy {
  const update = policyOf(next);
  const prior = policyOf(previous);
  if (prior.bonding_mode && !update.bonding_mode) update.bonding_mode = "auto";
  if (prior.server_selection && !update.server_selection) update.server_selection = "fixed";
  return update;
}

function eligible(server: GatewayServer) {
  return !server.error && server.profile.version === 3 && server.profile.target === "dual";
}

// Select by the stable exit, never by array position or display name. Older
// Agents send only the top-level profile and do not offer multi-server edits.
function selectExit(response: GatewayReply, exit?: string): GatewayReply {
  const list = response.servers;
  if (!list) return response;
  const selected = list.find(item => item.exit_id === exit) ?? list.find(item => !item.error) ?? list[0];
  return { ...response, profile: selected?.profile, exit_id: selected?.exit_id, adapters: selected?.adapters };
}

export function useGatewaySetup(active: boolean) {
  const [stage, setStage] = useState<GatewayStage>("welcome");
  const [saved, setSaved] = useState<GatewayReply>();
  const [profile, setProfile] = useState<GatewayProfile>();
  const [device, setDevice] = useState("");
  const [name, setName] = useState("");
  const [choices, setChoices] = useState<GatewayAdapter[]>([]);
  const [policy, setPolicy] = useState<GatewayPolicy>({});
  const [paths, setPaths] = useState<GatewayReply["paths"]>();
  const [pending, setPending] = useState<GatewayRequest["action"]>();
  const [error, setError] = useState("");
  const [checked, setChecked] = useState<Date>();
  const sequence = useRef(0);
  const busy = useRef(false);
  const baseline = useRef<GatewayReply | undefined>(undefined);
  const inventory = saved?.inventory ?? [];
  const server = saved?.servers?.find(item => item.exit_id === saved.exit_id);
  const editing = !!server && server.profile === profile;
  const validName = [...name.trim()].length <= 40 && /^[\p{L}\p{M}\p{N}\p{P}\p{S} ]*$/u.test(name.trim());
  const nameChanged = editing && name.trim() !== (server.name ?? "");
  const pathsChanged = !saved?.exit_id || saved.profile !== profile || choices.length !== saved.adapters?.length ||
    choices.some((a, i) => !match(a, saved.adapters![i]) || a.transport !== saved.adapters![i].transport);
  const supportsPolicy = !!saved?.servers && profile?.version === 3;
  const candidates = (saved?.servers ?? []).filter(item => (!editing || item !== server) && eligible(item));
  const selected = policy.fallback_ids ?? [];
  const validPolicy = !supportsPolicy || !policyOf(policy).server_selection ||
    (selected.length > 0 && selected.length <= 3 && new Set(selected).size === selected.length &&
      selected.every(id => candidates.some(item => item.id === id)));
  const policyChanged = supportsPolicy && JSON.stringify(policyOf(policy)) !== JSON.stringify(policyOf(editing ? server : undefined));
  const dirty = pathsChanged || nameChanged || policyChanged;
  const renameOnly = nameChanged && !pathsChanged && !policyChanged;

  function editPolicy(changes: GatewayPolicy) {
    setPolicy(current => policyOf({ ...current, ...changes }));
    setError("");
  }

  function edit(adapters: GatewayAdapter[]) {
    setChoices(adapters);
    setChecked(undefined);
    setPaths(undefined);
    setError("");
  }

  function navigate(next: GatewayStage) {
    setStage(next);
    setError("");
    if (next === "welcome" || next === "import") {
      setDevice("");
      setProfile(undefined);
      setName("");
      setPolicy({});
      edit([]);
    }
  }

  function restore(res: GatewayReply) {
    setSaved(res);
    setProfile(res.profile);
    const entry = res.servers?.find(item => item.exit_id === res.exit_id);
    setName(entry?.name ?? "");
    setPolicy(policyOf(entry));
    edit(res.adapters ?? []);
    setDevice("");
    setStage(res.profile ? "configure" : "welcome");
  }

  async function request(req: GatewayRequest, refresh = false) {
    if (busy.current) return;
    const id = ++sequence.current;
    busy.current = true;
    setPending(req.action);
    setError("");
    try {
      const response = await appServices.gateway.setup(req);
      if (id !== sequence.current) return;
      if (req.action === "inspect") {
        const res = selectExit(response, saved?.exit_id);
        const before = baseline.current;
        if (refresh && before?.revision && res.revision && before.revision !== res.revision) {
          setError("conflict");
          return;
        }
        if (refresh && before?.revision && !res.revision) {
          setError(res.error || "unavailable");
          return;
        }
        baseline.current = res;
        if (!refresh || !before?.revision) restore(res);
        else if (saved?.profile && saved.profile === profile) {
          // A certificate can expire without the plan revision changing.
          // Leave a different server being paired untouched.
          if (res.profile && res.exit_id === saved.exit_id) {
            setSaved(res);
            setProfile(res.profile);
          }
          else restore(res);
        } else setSaved(res);
        if (res.state !== "ok") setError(res.error || "unavailable");
        return;
      }
      const res = response;
      if (req.action === "save" || req.action === "verify") {
        setPaths(res.paths);
        setChecked(res.state === "ok" ? new Date() : undefined);
      }
      if (res.state !== "ok") { setError(res.error || "unavailable"); return; }
      if (req.action === "identity") {
        if (!res.device || !/^[A-Za-z0-9+/]+={0,2}$/.test(res.device)) { setError("identity"); return; }
        setDevice(res.device);
        setProfile(req.profile);
        edit(inventory.slice(0, 4).map(({ if_index, source_ipv4 }) => ({ if_index, source_ipv4, transport: "auto" })));
        setStage("approve");
      } else if (req.action === "verify") {
        setStage("configure");
        setDevice("");
      } else {
        if (!res.revision || (req.action === "save" && !res.exit_id)) { setError("unavailable"); return; }
        window.dispatchEvent(new Event("hypomux:config-changed"));
        if (req.action === "save" && !saved?.servers) {
          const updated = { ...res, profile: req.profile, adapters: req.adapters, inventory };
          setSaved(updated);
          baseline.current = updated;
          return;
        }
        // Read the canonical list after each mutation. Never replay the write
        // if the follow-up read fails or observes a second revision.
        const expected = req.action === "delete" ? undefined : req.action === "save" ? res.exit_id : saved?.exit_id;
        baseline.current = undefined;
        const snapshot = await appServices.gateway.setup({ action: "inspect" });
        if (id !== sequence.current) return;
        if (snapshot.state !== "ok" || !snapshot.servers || !snapshot.revision) {
          setSaved({ state: "error" });
          setError(snapshot.error || "unavailable");
          return;
        }
        const updated = selectExit(snapshot, expected);
        baseline.current = updated;
        restore(updated);
        if (snapshot.revision !== res.revision || (expected && updated.exit_id !== expected)) setError("conflict");
        else if (req.action === "save") {
          setPaths(res.paths);
          setChecked(new Date());
        }
      }
    } catch {
      if (id !== sequence.current) return;
      if (!baseline.current) setSaved({ state: "error" });
      setChecked(undefined);
      setPaths(undefined);
      setError("unavailable");
    } finally {
      if (id === sequence.current) { setPending(undefined); busy.current = false; }
    }
  }

  useEffect(() => {
    if (!active) return;
    void request({ action: "inspect" }, true);
    return () => {
      // Never replay a write on return. Re-read the saved revision instead.
      sequence.current++;
      busy.current = false;
      setChecked(undefined);
      setPaths(undefined);
    };
  }, [active]);

  function check(save: boolean) {
    if (!profile || !validName || (save && !validPolicy)) return;
    if (save && saved?.revision && server && renameOnly) {
      void request({ action: "rename", server_id: server.id, revision: saved.revision, name: name.trim() });
      return;
    }
    if (!choices.length) return;
    if (save && saved?.revision) {
      void request({ action: "save", profile, adapters: choices, revision: saved.revision,
        ...(supportsPolicy ? policyUpdate(policy, editing ? server : undefined) : {}),
        ...(saved.servers ? { name: name.trim(), ...(editing ? { server_id: server.id } : {}) } : {}) });
    } else if (!save) void request({ action: "verify", profile, adapters: choices });
  }

  const missing = choices.some(a => !inventory.some(n => match(a,n)));
  return { stage, navigate, saved, inventory, profile, device, paths, choices, pending, error, checked, dirty, missing,
    server, editing, name, validName, renameOnly, setName,
    policy, editPolicy, candidates, supportsPolicy, validPolicy,
    select: (exit: string) => {
      if (!saved?.servers?.some(item => item.exit_id === exit) || busy.current || dirty) return;
      restore(selectExit(saved, exit));
    },
    changeSavedServer: (action: "delete" | "clear_fallbacks", id: string) => {
      if (server?.id !== id || !saved?.revision || !editing || dirty) return;
      if (action === "clear_fallbacks" && !server.fallback_ids?.length) return;
      void request({ action, server_id: id, revision: saved.revision });
    },
    edit, check, restore: () => saved && restore(saved),
    load: (reset = false) => request({ action: "inspect" }, !reset),
    prepare: (next: GatewayProfile) => request({ action: "identity", profile: next }) };
}
