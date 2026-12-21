import {
  ColorArea, ColorField, ColorPicker, ColorSlider, ColorSwatch, ColorSwatchPicker, Label,
  type ColorPickerProps,
} from "@heroui/react";
import { Pipette } from "lucide-react";
import { useState } from "react";
import { accentColours, resolveAccent } from "../../theme/appearance.presets";
import type { AccentPreset } from "../../theme/appearance.types";
import type { Preferences } from "./usePreferences";

type Model = Preferences["appearance"];
type Color = Parameters<NonNullable<ColorPickerProps["onChange"]>>[0];

type FieldProps = {
  label: string;
  color: string;
  onChange: (value: string) => void;
  text: Model["text"];
  withSpectrum?: boolean;
};

export function ColorControl({ label, color, onChange, text, withSpectrum = false }: FieldProps) {
  // Keeping the HSB value preserves the hue at zero saturation and avoids rounding on a drag.
  const [selection, setSelection] = useState<Color>();
  const value = selection?.toString("hex").toLowerCase() === color.toLowerCase() ? selection : color;
  const change = (next: Color) => {
    setSelection(next);
    onChange(next.toString("hex"));
  };
  const hue = text("色相", "Hue");
  return (
    <div className="color-control" data-spectrum={withSpectrum}>
      {withSpectrum && (
        <ColorSlider aria-label={label + " · " + hue} channel="hue" colorSpace="hsb" value={value} onChange={change}>
          <ColorSlider.Track><ColorSlider.Thumb /></ColorSlider.Track>
        </ColorSlider>
      )}
      <ColorPicker value={value} onChange={change}>
        <ColorPicker.Trigger className="palette-trigger" aria-label={label}>
          <ColorSwatch size="sm" />
          <span>{color.toUpperCase()}</span>
          <Pipette size={15} aria-hidden="true" />
        </ColorPicker.Trigger>
        <ColorPicker.Popover className="palette-popover" placement="bottom end" containerPadding={12}>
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
  const choices: [Exclude<AccentPreset, "custom">, string][] = [
    ["hypomux", "HypoMux"], ["system", text("经典蓝", "Classic blue")],
    ["purple", text("紫罗兰", "Violet")], ["rose", text("玫瑰", "Rose")],
    ["orange", text("琥珀", "Amber")], ["green", text("森林", "Forest")], ["cyan", text("青碧", "Teal")],
  ];

  return (
    <section className="accent-control">
      <div className="builder-field-heading">
        <h3>{text("强调色", "Accent")}</h3>
        <ColorSwatchPicker aria-label={text("常用强调色", "Accent swatches")} size="xs" value={color}
          onChange={value => {
            const selected = choices.find(([key]) => accentColours[key].toLowerCase() === value.toString("hex").toLowerCase());
            if (selected) updateAppearance({ accentPreset: selected[0] });
          }}>
          {choices.map(([key, name]) => (
            <ColorSwatchPicker.Item color={accentColours[key]} aria-label={name} key={key}>
              <ColorSwatchPicker.Swatch />
              <ColorSwatchPicker.Indicator />
            </ColorSwatchPicker.Item>
          ))}
        </ColorSwatchPicker>
      </div>
      <ColorControl label={text("自定义强调色", "Custom accent color")} color={color} text={text} withSpectrum
        onChange={customAccent => updateAppearance({ accentPreset: "custom", customAccent })} />
    </section>
  );
}
