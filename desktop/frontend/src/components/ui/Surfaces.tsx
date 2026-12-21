import { AlertDialog, Card, Modal } from "@heroui/react";
import { createContext, useContext, useMemo, type ComponentProps, type HTMLAttributes, type PropsWithChildren } from "react";
import { defaultAppearance } from "../../theme/appearance.presets";
import type { AppearanceSettings } from "../../theme/appearance.types";

type Surfaces = Pick<AppearanceSettings, "workspaceSurface" | "cardSurface" | "dialogBackdrop">;
const SurfaceSettings = createContext<Surfaces>(defaultAppearance);
export const useSurfaces = () => useContext(SurfaceSettings);

export function SurfaceProvider({ children, settings }: PropsWithChildren<{ settings: Surfaces }>) {
  const { workspaceSurface, cardSurface, dialogBackdrop } = settings;
  const value = useMemo(() => ({ workspaceSurface, cardSurface, dialogBackdrop }), [workspaceSurface, cardSurface, dialogBackdrop]);
  return <SurfaceSettings.Provider value={value}>{children}</SurfaceSettings.Provider>;
}

// Preserve the section or article landmark while HeroUI owns the card and its field context.
type PanelProps = HTMLAttributes<HTMLElement> & { as?: "section" | "article" | "aside" };
export function Panel({ as: Element = "section", className = "", children, ...props }: PanelProps) {
  const { cardSurface } = useSurfaces();
  return (
    <Card variant={cardSurface} className={("hm-card " + className).trim()}
      render={cardProps => <Element {...cardProps} {...props} />}>
      {children}
    </Card>
  );
}

export function DialogBackdrop(props: ComponentProps<typeof Modal.Backdrop>) {
  return <Modal.Backdrop variant={useSurfaces().dialogBackdrop} {...props} />;
}

export function ConfirmationBackdrop(props: ComponentProps<typeof AlertDialog.Backdrop>) {
  return <AlertDialog.Backdrop variant={useSurfaces().dialogBackdrop} {...props} />;
}
