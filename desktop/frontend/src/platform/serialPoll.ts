export type SerialPollOptions = {
  immediate?: boolean;
  isActive?: () => boolean;
};

const pageIsVisible = () => typeof document === "undefined" || document.visibilityState !== "hidden";

/** A hidden window keeps the next deadline without waking the WebView.
 * While the request is in flight there is no deadline to resume. */
export const startSerialPoll = (
  task: () => Promise<void>,
  intervalMs: number | (() => number),
  options: SerialPollOptions = {},
) => {
  let stopped = false;
  let due: number | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const arm = () => {
    if (timer !== undefined) globalThis.clearTimeout(timer);
    timer = undefined;
    if (!stopped && due !== undefined && pageIsVisible()) {
      timer = globalThis.setTimeout(() => void run(), Math.max(0, due - Date.now()));
    }
  };
  const run = async () => {
    timer = undefined;
    if (stopped || !pageIsVisible()) return;
    due = undefined;
    if (options.isActive?.() ?? true) {
      await task().catch(() => undefined);
    }
    if (!stopped) schedule();
  };
  const schedule = () => {
    due = Date.now() + (typeof intervalMs === "function" ? intervalMs() : intervalMs);
    arm();
  };
  if (typeof document !== "undefined") document.addEventListener("visibilitychange", arm);
  if (options.immediate) {
    due = Date.now();
    void run();
  } else schedule();

  return () => {
    stopped = true;
    if (typeof document !== "undefined") document.removeEventListener("visibilitychange", arm);
    if (timer !== undefined) globalThis.clearTimeout(timer);
  };
};
