import { useEffect, type RefObject } from "react";

// Keep shortcuts local to the visible list. Menus, pickers, dialogs and the
// input method editor retain their own key handling.
export function useListShortcuts(active: boolean, search: RefObject<HTMLInputElement | null>, create?: () => void) {
  useEffect(() => {
    if (!active) return;
    const onKey = (event: KeyboardEvent) => {
      if (!event.ctrlKey || event.shiftKey || event.altKey || event.metaKey || event.defaultPrevented || event.isComposing) return;
      const key = event.key.toLowerCase();
      if (key !== "f" && !(key === "n" && create)) return;
      if (document.querySelector('[role="dialog"], [role="menu"], [role="listbox"]')) return;
      event.preventDefault();
      if (key === "n") create?.();
      else {
        search.current?.focus();
        search.current?.select();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [active, search, create]);
}
