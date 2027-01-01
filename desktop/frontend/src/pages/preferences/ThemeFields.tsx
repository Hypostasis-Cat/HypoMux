import { ColorSwatch, Label, Radio, RadioGroup, Slider } from "@heroui/react";
import { Bell, Check, Type } from "lucide-react";
import { notificationPlacements, type InterfaceFont, type NotificationPlacement } from "../../theme/appearance.types";
import { useMotionMode } from "../../theme/motion";
import { Choice } from "../../components/ui/Choice";
import { Segments } from "../../components/ui/Segments";
import { accentColours } from "../../theme/appearance.presets";
import { curveColors, matchingTheme, themeOptions, themePatch } from "../../theme/palette";
import { AccentPicker, ColorControl } from "./AccentPicker";
import type { Preferences } from "./usePreferences";

export type StyleModel = Preferences["appearance"];

type SliderProps = {
  label: string;
  value: number;
  min?: number;
  max?: number;
  unit?: string;
  change: (value: number) => void;
};

export function StyleSlider({ label, value, min = 0, max = 100, unit = "%", change }: SliderProps) {
  return (
    <Slider className="builder-slider" minValue={min} maxValue={max} value={value}
      onChange={next => { if (typeof next === "number") change(next); }}>
      <Label>{label}</Label>
      <Slider.Output>{value}{unit}</Slider.Output>
      <Slider.Track><Slider.Fill /><Slider.Thumb /></Slider.Track>
    </Slider>
  );
}

export function ThemeFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text, resolvedMode } = model;
  const theme = matchingTheme(appearance);
  const fontLabel = text("界面字体", "Font family");
  return (
    <div className="theme-fields">
      <RadioGroup className="theme-options" orientation="horizontal" value={theme?.id ?? ""}
        aria-description={theme ? undefined : text("当前为自定义", "Custom colours")} onChange={key => {
          const option = themeOptions.find(item => item.id === key);
          if (option) updateAppearance(themePatch(option));
        }}>
        <Label>{text("配色", "Color palette")}{!theme && <span aria-hidden="true">{text("当前为自定义", "Custom colours")}</span>}</Label>
        {themeOptions.map(item => {
          const pair = curveColors(accentColours[item.id], item.uploadColor, resolvedMode);
          return (
            <Radio key={item.id} value={item.id} aria-label={text(item.zh, item.en)}>
              <Radio.Content>
                <span className="theme-pair" aria-hidden="true">
                  <ColorSwatch color={pair.download} />
                  <ColorSwatch color={pair.upload} />
                </span>
                <Label>{text(item.zh, item.en)}</Label>
                <Check size={14} aria-hidden="true" />
              </Radio.Content>
            </Radio>
          );
        })}
      </RadioGroup>
      <AccentPicker model={model} />
      <section>
        <h3>{text("上传曲线颜色", "Upload color")}</h3>
        <ColorControl label={text("上传曲线颜色", "Upload color")} color={appearance.uploadColor} text={text}
          onChange={uploadColor => updateAppearance({ uploadColor })} />
      </section>
      <Choice label={fontLabel} caption={fontLabel} className="font-choice" icon={<Type size={16} />} value={appearance.fontFamily}
        items={[
          { id: "inter", label: text("Noto Sans SC", "Inter + Noto Sans SC") }, { id: "system", label: text("系统默认", "System") },
          { id: "deng", label: text("等线", "DengXian") }, { id: "serif", label: text("衬线体", "Serif") },
        ]} onChange={id => updateAppearance({ fontFamily: id as InterfaceFont })} />
    </div>
  );
}

export function DisplayFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
  const systemReduced = useMotionMode() === "reduced" && appearance.motion === "standard";
  const densityTitle = text("界面密度", "Density");
  const motionTitle = text("界面动效", "Motion");
  const placementTitle = text("通知位置", "Notification position");
  const positions: Record<NotificationPlacement, string> = {
    "top start": text("左上角", "Top left"),
    top: text("顶部居中", "Top center"),
    "top end": text("右上角", "Top right"),
    "bottom start": text("左下角", "Bottom left"),
    bottom: text("底部居中", "Bottom center"),
    "bottom end": text("右下角", "Bottom right"),
  };
  return (
    <div className="display-fields">
      <section>
        <h3>{densityTitle}</h3>
        <Segments label={densityTitle} value={appearance.density} items={[
          { value: "compact", label: text("紧凑", "Compact") },
          { value: "standard", label: text("标准", "Default") },
          { value: "comfortable", label: text("宽松", "Roomy") },
        ]} onChange={density => updateAppearance({ density })} />
      </section>
      <section>
        <h3>{motionTitle}</h3>
        <Segments label={motionTitle} value={appearance.motion} items={[
          { value: "standard", label: text("完整", "Full") },
          { value: "reduced", label: text("减少", "Reduced") },
          { value: "off", label: text("关闭", "Off") },
        ]} onChange={motion => updateAppearance({ motion })} />
      </section>
      <Choice className="notification-position" label={placementTitle} caption={placementTitle}
        icon={<Bell size={16} aria-hidden="true" />} value={appearance.notificationPlacement}
        items={notificationPlacements.map(id => ({ id, label: positions[id] }))}
        onChange={id => {
          const notificationPlacement = notificationPlacements.find(position => position === id);
          if (!notificationPlacement || notificationPlacement === appearance.notificationPlacement) return;
          updateAppearance({ notificationPlacement });
          model.notify(text("通知位置已更新", "Notification position updated"), positions[notificationPlacement], "success");
        }} />
      {systemReduced && <p className="motion-preference-note" role="status">
        {text("系统已开启减少动态效果，位移、回弹和悬停光效已暂停。", "System motion settings have paused movement, spring effects and card glow.")}
      </p>}
    </div>
  );
}
