import { useEffect, type RefObject } from "react";

// HeroUI renders its overlays outside the shell. A dialog does not always
// carry aria-modal, and a menu can stay mounted during its exit animation.
// React Aria also gives non-modal toasts the alertdialog role.
export function overlayOwnsKeyboard() {
  return !!document.querySelector(
    ':is([aria-modal="true"], dialog[open], [role="dialog"], [role="alertdialog"], [role="menu"], [role="listbox"]):not([data-slot="toast"], [hidden], [hidden] *, [inert], [inert] *)',
  );
}

// Keep shortcuts local to the visible list. Menus, pickers, dialogs and the
// input method editor retain their own key handling.
export function useListShortcuts(active: boolean, search: RefObject<HTMLInputElement | null>, create?: () => void) {
  useEffect(() => {
    if (!active) return;
    const onKey = (event: KeyboardEvent) => {
      if (!event.ctrlKey || event.shiftKey || event.altKey || event.metaKey || event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
      const key = event.key.toLowerCase();
      if (key !== "f" && !(key === "n" && create)) return;
      if (overlayOwnsKeyboard()) return;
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
