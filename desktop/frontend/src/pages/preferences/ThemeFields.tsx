import { ColorSwatch, Label, Radio, RadioGroup, Slider } from "@heroui/react";
import { Check, Type } from "lucide-react";
import { Toggle } from "../../components/ui/Toggle";
import type { InterfaceFont } from "../../theme/appearance.types";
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
  className?: string;
};

export function StyleSlider({ label, value, min = 0, max = 100, unit = "%", change, className = "" }: SliderProps) {
  return (
    <Slider className={"builder-slider " + className} minValue={min} maxValue={max} value={value}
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
        <Label>{text("内置主题", "Built-in themes")}{!theme && <span aria-hidden="true">{text("当前为自定义", "Custom colours")}</span>}</Label>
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
        <ColorControl label={text("上传曲线颜色", "Upload color")} color={appearance.uploadColor} text={text} placement="right bottom"
          onChange={uploadColor => updateAppearance({ uploadColor })} />
      </section>
      <StyleSlider label={text("底色浓度", "Base tint")} value={appearance.baseChroma} className="neutral-tint"
        change={baseChroma => updateAppearance({ baseChroma })} />
      <Choice label={fontLabel} caption={fontLabel} className="font-choice" icon={<Type size={16} />} value={appearance.fontFamily}
        items={[
          { id: "inter", label: text("Noto Sans SC", "Inter + Noto Sans SC") }, { id: "system", label: text("系统默认", "System") },
          { id: "deng", label: text("等线", "DengXian") }, { id: "serif", label: text("衬线体", "Serif") },
        ]} onChange={id => updateAppearance({ fontFamily: id as InterfaceFont })} />
      <StyleSlider label={text("界面圆角", "Radius")} value={appearance.radius} max={24} unit=" px"
        change={radius => updateAppearance({ radius })} />
      <StyleSlider label={text("表单圆角", "Field radius")} value={appearance.formRadius} max={20} unit=" px"
        change={formRadius => updateAppearance({ formRadius })} />
    </div>
  );
}

export function DisplayFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
  const systemReduced = useMotionMode() === "reduced" && appearance.motion === "standard";
  const densityTitle = text("界面密度", "Density");
  const motionTitle = text("界面动效", "Motion");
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
      <StyleSlider label={text("曲线填充浓度", "Chart fill")} value={appearance.chartFill}
        change={chartFill => updateAppearance({ chartFill })} />
      <div className="display-toggles">
        <Toggle label={text("表单描边", "Field borders")} checked={appearance.fieldOutline}
          onChange={fieldOutline => updateAppearance({ fieldOutline })}>{text("表单描边", "Field borders")}</Toggle>
        <Toggle label={text("悬停光效", "Card glow")} checked={appearance.cardGlow} disabled={appearance.motion !== "standard" || systemReduced}
          onChange={cardGlow => updateAppearance({ cardGlow })}>{text("悬停光效", "Card glow")}</Toggle>
        <Toggle label={text("速率使用等宽数字", "Monospaced speeds")} checked={appearance.monospaceNumbers}
          onChange={monospaceNumbers => updateAppearance({ monospaceNumbers })}>
          {text("速率使用等宽数字", "Monospaced speeds")}
        </Toggle>
      </div>
      {systemReduced && <p className="motion-preference-note" role="status">
        {text("系统已开启减少动态效果，位移、回弹和悬停光效已暂停。", "System motion settings have paused movement, spring effects and card glow.")}
      </p>}
    </div>
  );
}
