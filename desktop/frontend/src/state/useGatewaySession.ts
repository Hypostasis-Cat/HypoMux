import { useEffect, useRef, useState } from "react";
import { startSerialPoll } from "../platform/serialPoll";
import { appServices, type MultipathRequest, type MultipathStatus } from "../platform/services";

export type GatewayTask = "test" | "proxy";
export type GatewaySession = ReturnType<typeof useGatewaySession>;
type Drafts = Record<GatewayTask, MultipathRequest> & { localMode: "independent" | "shared" };

const live = (s?: MultipathStatus) => s?.state === "running" || s?.state === "listening";

// A running task is polled even while the setup form is open. Avoid replacing
// the whole page's state when the Agent returns a fresh copy of the same reply.
const unchangedTask = (current: MultipathStatus | undefined, next: MultipathStatus) =>
  current && live(current) && current.state === next.state && current.mode === next.mode &&
  current.scheduler === next.scheduler && current.exit_id === next.exit_id && current.target === next.target &&
  current.expires_at === next.expires_at && current.plan_path === next.plan_path &&
  current.error === next.error && current.result === next.result &&
  current.proxy?.address === next.proxy?.address && current.proxy?.user === next.proxy?.user &&
  current.proxy?.password === next.proxy?.password;

export function useGatewaySession(active: boolean) {
  const [visible, setVisible] = useState(!document.hidden);
  const [status, setStatus] = useState<MultipathStatus>();
  const [drafts, setDrafts] = useState<Drafts>({
    test: { mode: "independent", scheduler: "adaptive" },
    proxy: { mode: "proxy", scheduler: "adaptive" },
    localMode: "independent",
  });
  const setDraft = (task: GatewayTask, draft: MultipathRequest) => {
    setDrafts(current => {
      const { mode, scheduler } = draft;
      const prior = current[task];
      // A local status reply contains no exit. Keep the last manually entered
      // node for the next upload, without including it in a local request.
      if (mode === "independent" || mode === "shared") {
        if (current.localMode === mode && current.test.mode === mode && current.test.scheduler === scheduler) return current;
        return { ...current, localMode: mode, test: { ...current.test, mode, scheduler } };
      }
      if (prior.mode === mode && prior.scheduler === scheduler && prior.exit_id === draft.exit_id && prior.target === draft.target) return current;
      return { ...current, [task]: draft };
    });
  };
  const [pending, setPending] = useState(false);
  const [readFailed, setReadFailed] = useState(false);
  const [error, setError] = useState<{ task: GatewayTask; code: string }>();
  const initialized = useRef(false);
  const busy = useRef(false);
  const revision = useRef(0);
  const open = active && visible;

  useEffect(() => {
    if (!active) return;
    const update = () => setVisible(!document.hidden);
    update();
    document.addEventListener("visibilitychange", update);
    return () => document.removeEventListener("visibilitychange", update);
  }, [active]);

  // The Agent owns the session. Discard its credentials when this view goes
  // away and re-read status on return without starting or stopping anything.
  // Keep the same poller when the first read finds an existing task, so
  // monitoring starts on the next tick instead of issuing a second read.
  const polling = !status || live(status);
  useEffect(() => {
    if (!open) {
      revision.current++;
      setStatus(undefined);
      setReadFailed(false);
      return;
    }
    if (!polling || pending || readFailed) return;
    const token = ++revision.current;
    const stop = startSerialPoll(async () => {
      try {
        const snapshot = await appServices.multipath.status();
        if (token !== revision.current) return;
        if ((!initialized.current || live(snapshot)) && snapshot.mode && snapshot.scheduler) {
          const { mode, scheduler, exit_id, target } = snapshot;
          setDraft(mode === "proxy" ? "proxy" : "test", { mode, scheduler, exit_id, target });
        }
        initialized.current = true;
        setStatus(current => unchangedTask(current, snapshot) ? current : snapshot);
        setError(current => current?.code === "busy" ? undefined : current);
      } catch {
        if (token === revision.current) {
          setStatus(current => current?.proxy ? { ...current, proxy: undefined } : current);
          setReadFailed(true);
        }
      }
    }, 1000, { immediate: true });
    return () => {
      if (token === revision.current) revision.current++;
      stop();
    };
  }, [open, polling, pending, readFailed]);

  const change = async (task: GatewayTask, request?: MultipathRequest) => {
    if (busy.current || !open || (request && (readFailed || !status || live(status)))) return;
    busy.current = true;
    const token = ++revision.current;
    setError(undefined);
    setPending(true);
    try {
      const next = await (request ? appServices.multipath.start(request) : appServices.multipath.stop());
      if (token !== revision.current) return;
      if (next.state === "error" && next.error === "busy") {
        setError({ task, code: "busy" });
        setStatus(undefined);
      } else setStatus(next.state === "error" && !next.mode ? { ...request, ...next } : next);
    } catch {
      // A failed reply does not tell us whether the write took effect.
      if (token !== revision.current) return;
      setError({ task, code: "unavailable" });
      setStatus(undefined);
    } finally {
      busy.current = false;
      setPending(false);
      setReadFailed(false);
    }
  };
  const running: GatewayTask | undefined = live(status) ? status?.mode === "proxy" ? "proxy" : "test" : undefined;
  const locked = !open || !status || !!running || pending || readFailed;
  return { status, drafts, setDraft, pending, open, running, locked, change, readFailed,
    retry: () => setReadFailed(false), error };
}
