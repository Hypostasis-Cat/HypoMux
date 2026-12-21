import { Button, Separator, Tabs } from "@heroui/react";
import { Image, Layers, Monitor, Moon, Palette, Redo2, RotateCcw, Shuffle, SlidersHorizontal, Sun, Undo2 } from "lucide-react";
import { useRef, useState } from "react";
import { IconAction } from "../../components/ui/IconAction";
import { Segments } from "../../components/ui/Segments";
import { defaultAppearance } from "../../theme/appearance.presets";
import type { AppearanceSettings } from "../../theme/appearance.types";
import { matchingTheme, themeOptions, themePatch } from "../../theme/palette";
import { BackgroundFields } from "./BackgroundFields";
import { StylePreview, type PreviewView } from "./StylePreview";
import { DisplayFields, SurfaceFields, ThemeFields, type StyleModel } from "./ThemeFields";
import "./appearance.css";

const panels = { theme: ThemeFields, material: SurfaceFields, background: BackgroundFields, display: DisplayFields };
type PanelKey = keyof typeof panels;
type History = { past: AppearanceSettings[]; future: AppearanceSettings[] };
const limit = 30;

function useAppearanceHistory(model: StyleModel) {
  const { appearance, updateAppearance } = model;
  const [history, setHistory] = useState<History>({ past: [], future: [] });
  const last = useRef({ field: "", at: 0 });

  function change(patch: Partial<AppearanceSettings>) {
    const keys = Object.keys(patch) as (keyof AppearanceSettings)[];
    if (keys.every(key => patch[key] === appearance[key])) return;
    const now = performance.now();
    // Coalesce a slider or color drag so one undo restores the initial value.
    const field = keys.join(",");
    const continuous = (keys.length === 1 && typeof patch[keys[0]] === "number")
      || ["accentPreset,customAccent", "solidBackground", "gradientBackground", "uploadColor"].includes(field);
    if (!continuous || last.current.field !== field || now - last.current.at > 700) {
      setHistory(h => ({ past: [...h.past.slice(1 - limit), appearance], future: [] }));
    }
    last.current = { field, at: now };
    updateAppearance(patch);
  }

  function step(direction: "past" | "future") {
    const to = direction === "past" ? "future" : "past";
    const target = history[direction].at(-1);
    if (!target) return;
    setHistory({ ...history, [direction]: history[direction].slice(0, -1), [to]: [...history[to], appearance] });
    last.current = { field: "", at: 0 };
    updateAppearance({ ...target, localBackgroundUrl: target.localBackgroundUrl });
  }

  return {
    change,
    undo: history.past.length ? () => step("past") : undefined,
    redo: history.future.length ? () => step("future") : undefined,
  };
}

export function AppearancePreferences({ appearance: source }: { appearance: StyleModel }) {
  const { appearance, text } = source;
  const { change, undo, redo } = useAppearanceHistory(source);
  const model = { ...source, updateAppearance: change };
  const [selected, setSelected] = useState<PanelKey>("theme");
  const [view, setView] = useState<PreviewView>("overview");
  const Panel = panels[selected];
  const shuffle = () => {
    const current = matchingTheme(appearance);
    const alternatives = themeOptions.filter(option => option !== current);
    change(themePatch(alternatives[Math.floor(Math.random() * alternatives.length)]));
  };
  const tabs = [
    { id: "theme", label: text("主题", "Theme"), Icon: Palette },
    { id: "material", label: text("材质", "Surfaces"), Icon: Layers },
    { id: "background", label: text("背景", "Background"), Icon: Image },
    { id: "display", label: text("布局与动效", "Layout & motion"), Icon: SlidersHorizontal },
  ];
  return (
    <div className="theme-builder">
      <header className="builder-toolbar">
        <div className="builder-actions">
          <IconAction label={text("撤销", "Undo")} isDisabled={!undo} onPress={undo}><Undo2 size={17} /></IconAction>
          <IconAction label={text("重做", "Redo")} isDisabled={!redo} onPress={redo}><Redo2 size={17} /></IconAction>
          <Separator orientation="vertical" />
          <IconAction label={text("随机主题", "Shuffle theme")} onPress={shuffle}><Shuffle size={16} /></IconAction>
        </div>
        <Segments label={text("实时预览", "Live preview")} value={view} onChange={setView} items={[
          { value: "overview", label: text("概览预览", "Overview") },
          { value: "controls", label: text("组件预览", "Components") },
        ]} />
        <Segments label={text("明暗模式", "Color mode")} value={appearance.mode} items={[
          { value: "light", label: text("浅色", "Light"), icon: Sun },
          { value: "dark", label: text("深色", "Dark"), icon: Moon },
          { value: "system", label: text("跟随系统", "System"), icon: Monitor },
        ]} onChange={mode => change({ mode })} />
      </header>
      <StylePreview model={model} view={view} />
      <div className="builder-settings">
        <Tabs className="builder-tabs" variant="secondary" selectedKey={selected}
          onSelectionChange={key => setSelected(key as PanelKey)}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={text("外观设置", "Appearance settings")}>
              {tabs.map(({ id, Icon, label }) => (
                <Tabs.Tab key={id} id={id}><Icon size={16} aria-hidden="true" />{label}<Tabs.Indicator /></Tabs.Tab>
              ))}
            </Tabs.List>
          </Tabs.ListContainer>
          <Tabs.Panel id={selected} className="builder-panel">
            <Panel model={model} />
          </Tabs.Panel>
        </Tabs>
        <Button className="builder-reset" size="sm" variant="ghost" aria-label={text("恢复默认", "Reset all")}
          onPress={() => change({ ...defaultAppearance, localBackgroundUrl: appearance.localBackgroundUrl })}>
          <RotateCcw size={15} /><span>{text("恢复默认", "Reset all")}</span>
        </Button>
      </div>
    </div>
  );
}
