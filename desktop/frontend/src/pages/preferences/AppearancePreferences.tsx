import { Button, Label, Radio, RadioGroup, Separator } from "@heroui/react";
import { Monitor, Moon, Redo2, RotateCcw, Sun, Undo2 } from "lucide-react";
import { useRef, useState } from "react";
import { IconAction } from "../../components/ui/IconAction";
import { Segments } from "../../components/ui/Segments";
import { defaultAppearance } from "../../theme/appearance.presets";
import { interfaceStyles, type AppearanceSettings } from "../../theme/appearance.types";
import { Panel } from "../../components/ui/Surfaces";
import { NoticeTransition } from "../../components/ui/NoticeTransition";
import { BackgroundFields } from "./BackgroundFields";
import { DisplayFields, StyleSlider, ThemeFields, type StyleModel } from "./ThemeFields";
import "./appearance.css";

type AppearanceChange = Partial<AppearanceSettings>;
type History = { past: AppearanceChange[]; future: AppearanceChange[] };
const limit = 30;

// Record only what this edit owns. A later quick switch in the sidebar, or
// a wallpaper loaded asynchronously, must survive undoing a card choice.
function beforeEdit(current: AppearanceSettings, keys: (keyof AppearanceSettings)[]): AppearanceChange {
  return Object.fromEntries(keys.map(key => [key, current[key]]));
}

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
      const previous = beforeEdit(appearance, keys);
      setHistory(h => ({ past: [...h.past.slice(1 - limit), previous], future: [] }));
    }
    last.current = { field, at: now };
    updateAppearance(patch);
  }

  function step(direction: "past" | "future") {
    const to = direction === "past" ? "future" : "past";
    const target = history[direction].at(-1);
    if (!target) return;
    const previous = beforeEdit(appearance, Object.keys(target) as (keyof AppearanceSettings)[]);
    setHistory({ ...history, [direction]: history[direction].slice(0, -1), [to]: [...history[to], previous] });
    last.current = { field: "", at: 0 };
    updateAppearance(target);
  }

  return {
    change,
    undo: history.past.length ? () => step("past") : undefined,
    redo: history.future.length ? () => step("future") : undefined,
  };
}

function StyleChoices({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text, materialFallback } = model;
  const names = {
    default: [text("不透明", "Opaque"), text("实色卡片", "Solid cards")],
    mica: [text("云母", "Mica"), text("壁纸取色", "Wallpaper tint")],
    acrylic: [text("亚克力", "Acrylic"), text("后方窗口", "Windows behind")],
    glass: [text("高斯模糊", "Gaussian blur"), text("应用内背景", "In-app background")],
  };
  return (
    <div className="style-fields">
      <RadioGroup className="style-options" orientation="horizontal" aria-label={text("界面风格", "Window style")}
        value={appearance.interfaceStyle} onChange={key => {
          const interfaceStyle = interfaceStyles.find(id => id === key);
          if (interfaceStyle) updateAppearance({ interfaceStyle });
        }}>
        {interfaceStyles.map(id => (
          <Radio key={id} value={id} aria-label={names[id][0]} aria-description={names[id][1]}>
            <Radio.Content>
              <span className="style-art" data-style={id} aria-hidden="true">
                <span className="style-window">
                  <span className="style-rail" />
                  <span className="style-graph">
                    <svg viewBox="0 0 100 34" preserveAspectRatio="none" fill="none" strokeWidth="1.6">
                      <path stroke="var(--down)" d="M0 24 Q9 24 16 14 T31 13 T47 17 T63 9 T82 12 T100 4" />
                      <path stroke="var(--up)" d="M0 30 Q9 26 16 28 T31 27 T47 28 T63 26 T82 24 T100 23" />
                    </svg>
                  </span>
                  <span className="style-links" />
                </span>
              </span>
              <Radio.Control><Radio.Indicator /></Radio.Control>
              <Label>{names[id][0]}</Label>
              <span className="style-source">{names[id][1]}</span>
            </Radio.Content>
          </Radio>
        ))}
      </RadioGroup>
      <NoticeTransition>
        {materialFallback && <p role="status" className="material-note">
          {text("当前环境无法使用所选 Windows 材质，已切换到应用内背景。", "This Windows material is unavailable here. Using the in-app background.")}
        </p>}
      </NoticeTransition>
    </div>
  );
}

function MaterialFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text, materialFallback } = model;
  const { interfaceStyle: style, glassTransparency, glassBlur } = appearance;
  const native = (style === "mica" || style === "acrylic") && !materialFallback;
  return (
    <Panel className="builder-panel">
      <div className="background-heading" data-adjustable={native && style === "acrylic" && !model.fixedBlur}>
        {!native && <h3>{text("背景", "Background")}</h3>}
        {style !== "default" && <StyleSlider label={text("透明度", "Transparency")} value={glassTransparency}
          change={value => updateAppearance({ glassTransparency: value })} />}
        {native && style === "mica" && <span className="material-hint">
          {text("云母提取桌面壁纸的颜色，窗口失去焦点时会变淡。", "Mica picks up wallpaper colors and fades when the window loses focus.")}
        </span>}
        {native && style === "acrylic" && !model.fixedBlur &&
          <StyleSlider label={text("模糊程度", "Blur")} unit=" px" max={96}
            value={appearance.acrylicBlur} change={acrylicBlur => updateAppearance({ acrylicBlur })} />}
        {native && style === "acrylic" && model.fixedBlur && <span className="material-hint" role="status">
          {text("当前系统仅支持固定强度的亚克力模糊。", "This system only supports fixed acrylic blur.")}
        </span>}
        {!native && style !== "default" && <StyleSlider label={text("模糊程度", "Blur")} unit=" px" min={1} max={48}
          value={glassBlur} change={value => updateAppearance({ glassBlur: value })} />}
      </div>
      {native && style === "acrylic" && !model.fixedBlur && <span className="material-hint">
        {text("0 px 保留 Windows 原生模糊，向右调可增强模糊效果。", "At 0 px, Windows applies its standard blur. Increase the value for a softer background.")}
      </span>}
      {!native && <BackgroundFields model={model} />}
      {!native && style !== "default" && ["system", "solid"].includes(appearance.backgroundSource) &&
        <span className="material-hint">
          {text("纯色背景没有可模糊的细节，选「晨曦」或本地图片可看到透色效果。",
            "Solid backgrounds have no detail to blur. Try Dawn or a local image to see the glass effect.")}
        </span>}
      <span className="transparency-note" role="status">
        {text("系统已限制透明效果，当前使用实色背景。", "System settings limit transparency. A solid background is in use.")}
      </span>
    </Panel>
  );
}

export function AppearancePreferences({ appearance: source }: { appearance: StyleModel }) {
  const { appearance, text } = source;
  const { change, undo, redo } = useAppearanceHistory(source);
  const model = { ...source, updateAppearance: change };
  return (
    <div className="theme-builder">
      <header className="builder-toolbar">
        <h2>{text("界面风格", "Window style")}</h2>
        <Segments label={text("明暗模式", "Color mode")} value={appearance.mode} items={[
          { value: "light", label: text("浅色", "Light"), icon: Sun },
          { value: "system", label: text("跟随系统", "System"), icon: Monitor },
          { value: "dark", label: text("深色", "Dark"), icon: Moon },
        ]} onChange={mode => change({ mode })} />
        <div className="builder-actions">
          <Separator orientation="vertical" />
          <IconAction label={text("撤销", "Undo")} isDisabled={!undo} onPress={undo}><Undo2 size={16} /></IconAction>
          <IconAction label={text("重做", "Redo")} isDisabled={!redo} onPress={redo}><Redo2 size={16} /></IconAction>
          <Button className="builder-reset" variant="ghost" size="sm" aria-label={text("全部重置", "Reset all")}
            onPress={() => change({ ...defaultAppearance, localBackgroundUrl: appearance.localBackgroundUrl })}>
            <RotateCcw size={15} /><span>{text("全部重置", "Reset all")}</span>
          </Button>
        </div>
      </header>
      <StyleChoices model={model} />
      <MaterialFields model={model} />
      <Panel className="builder-panel">
        <ThemeFields model={model} />
        <DisplayFields model={model} />
      </Panel>
    </div>
  );
}
