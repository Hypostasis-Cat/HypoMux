import {
  ColorArea, ColorField, ColorPicker, ColorSlider, ColorSwatch, ColorSwatchPicker, Label,
  type ColorPickerProps,
} from "@heroui/react";
import { Pipette } from "lucide-react";
import { useState, type ReactNode } from "react";
import { accentColours, resolveAccent } from "../../theme/appearance.presets";
import { themeOptions } from "../../theme/palette";
import type { Preferences } from "./usePreferences";

type Model = Preferences["appearance"];
type Color = Parameters<NonNullable<ColorPickerProps["onChange"]>>[0];

type FieldProps = {
  label: string;
  color: string;
  onChange: (value: string) => void;
  placement?: "bottom start" | "bottom end";
  text: Model["text"];
  children?: ReactNode;
};

export function ColorControl({ label, color, onChange, text, children, placement = "bottom end" }: FieldProps) {
  // Keeping the HSB value preserves the hue at zero saturation and avoids rounding on a drag.
  const [selection, setSelection] = useState<Color>();
  const value = selection?.toString("hex").toLowerCase() === color.toLowerCase() ? selection : color;
  const change = (next: Color) => {
    setSelection(next);
    onChange(next.toString("hex"));
  };
  const hue = text("色相", "Hue");
  return (
    <div className="color-control">
      <ColorPicker value={value} onChange={change}>
        <ColorPicker.Trigger className="palette-trigger" aria-label={label}>
          <ColorSwatch size="sm" />
          <span>{color.toUpperCase()}</span>
          <Pipette size={15} aria-hidden="true" />
        </ColorPicker.Trigger>
        <ColorPicker.Popover className="palette-popover" placement={placement} containerPadding={12}>
          {children}
          <ColorArea aria-label={text("饱和度与亮度", "Saturation and brightness")}
            colorSpace="hsb" xChannel="saturation" yChannel="brightness">
            <ColorArea.Thumb />
          </ColorArea>
          <ColorSlider channel="hue" colorSpace="hsb">
            <Label>{hue}</Label>
            <ColorSlider.Output />
            <ColorSlider.Track><ColorSlider.Thumb /></ColorSlider.Track>
          </ColorSlider>
          <ColorField aria-label={text("十六进制色值", "Hex color")}>
            <ColorField.Group>
              <ColorField.Prefix><ColorSwatch size="sm" /></ColorField.Prefix>
              <ColorField.Input />
            </ColorField.Group>
          </ColorField>
        </ColorPicker.Popover>
      </ColorPicker>
    </div>
  );
}

export function AccentPicker({ model }: { model: Model }) {
  const { appearance, updateAppearance, text } = model;
  const color = resolveAccent(appearance);
  return (
    <section className="accent-control">
      <h3>{text("主题色与下载曲线", "Accent & download")}</h3>
      <ColorControl label={text("自定义强调色", "Custom accent color")} color={color} text={text} placement="bottom start"
        onChange={customAccent => updateAppearance({ accentPreset: "custom", customAccent })}>
        <ColorSwatchPicker aria-label={text("常用强调色", "Accent swatches")} size="sm" value={color}
          onChange={value => {
            const selected = themeOptions.find(({ id }) => accentColours[id].toLowerCase() === value.toString("hex").toLowerCase());
            if (selected) updateAppearance({ accentPreset: selected.id });
          }}>
          {themeOptions.map(({ id, zh, en }) => (
            <ColorSwatchPicker.Item color={accentColours[id]} aria-label={text(zh, en)} key={id}>
              <ColorSwatchPicker.Swatch />
              <ColorSwatchPicker.Indicator />
            </ColorSwatchPicker.Item>
          ))}
        </ColorSwatchPicker>
      </ColorControl>
    </section>
  );
}
