import { useEffect, useRef, useState } from "react";
import { startSerialPoll } from "../platform/serialPoll";
import { appServices, type MultipathRequest, type MultipathStatus } from "../platform/services";

export type GatewayTask = "test" | "proxy";
export type GatewaySession = ReturnType<typeof useGatewaySession>;
type Drafts = Record<GatewayTask, MultipathRequest> & { localMode: "independent" | "shared" };

const live = (s?: MultipathStatus) => s?.state === "running" || s?.state === "listening";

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
      // A local status reply contains no exit. Keep the last manually entered
      // node for the next upload, without including it in a local request.
      if (mode === "independent" || mode === "shared") {
        return { ...current, localMode: mode, test: { ...current.test, mode, scheduler } };
      }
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
    const update = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", update);
    return () => document.removeEventListener("visibilitychange", update);
  }, []);

  // The Agent owns the session. Discard its credentials when this view goes
  // away and re-read status on return without starting or stopping anything.
  const polling = !status ? "load" : live(status) ? "monitor" : "off";
  useEffect(() => {
    if (!open) {
      revision.current++;
      setStatus(undefined);
      setReadFailed(false);
      return;
    }
    if (polling === "off" || pending || readFailed) return;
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
        setStatus(snapshot);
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
