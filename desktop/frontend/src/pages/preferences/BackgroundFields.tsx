import { Button, Spinner, ToggleButton } from "@heroui/react";
import { Check, ImagePlus, Trash2 } from "lucide-react";
import { useEffect, useRef, useState, type CSSProperties } from "react";
import { Choice } from "../../components/ui/Choice";
import { Segments } from "../../components/ui/Segments";
import type { BackgroundAlignment, BackgroundSource } from "../../theme/appearance.types";
import { backgroundService } from "../../theme/background.service";
import { backgroundPresets, builtinBackgrounds, builtinBackgroundSizes } from "../../theme/wallpaper";
import { ColorControl } from "./AccentPicker";
import { StyleSlider, type StyleModel } from "./ThemeFields";

function GradientFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
  const gradient = appearance.gradientBackground;
  const colors = gradient.match(/#[0-9a-f]{6}/gi) ?? [];
  const stops = colors.length >= 2 ? colors.slice(0, 3) : ["#c4d7fc", "#f5d3e6"];
  const angle = Number(gradient.match(/(\d+)deg/)?.[1] ?? 135) % 361;
  const setGradient = (values: string[], degrees = angle) => {
    updateAppearance({ gradientBackground: "linear-gradient(" + degrees + "deg, " + values.join(", ") + ")" });
  };
  return (
    <div className="gradient-fields">
      {stops.map((color, index) => {
        const label = index === 0 ? text("起始色", "Start") : index === stops.length - 1 ? text("结束色", "End") : text("中间色", "Middle");
        return (
          <section key={index}>
            <h3>{label}</h3>
            <ColorControl color={color} text={text} label={label}
              onChange={next => setGradient(stops.map((value, i) => i === index ? next : value))} />
          </section>
        );
      })}
      <StyleSlider label={text("渐变角度", "Angle")} unit="°" max={360} value={angle}
        change={degrees => setGradient(stops, degrees)} />
    </div>
  );
}

export function BackgroundFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text, t, notify, backgroundInput } = model;
  const { backgroundSource: source, localBackgroundUrl: photo, builtinBackground } = appearance;
  const [reading, setReading] = useState(false);
  const readVersion = useRef(0);
  useEffect(() => {
    setReading(false);
    return () => { ++readVersion.current; };
  }, [source, photo, builtinBackground]);
  const choose = () => backgroundInput.current?.click();
  const read = async (file: File) => {
    const version = ++readVersion.current;
    setReading(true);
    try {
      const url = await backgroundService.readImage(file, text("图片格式不受支持", "Unsupported image format"));
      if (version !== readVersion.current) return;
      const image = new Image();
      image.src = url;
      await image.decode();
      if (version !== readVersion.current) return;
      if (image.naturalWidth > 16384 || image.naturalHeight > 16384) {
        throw new Error(text("图片宽高不能超过 16384 像素", "Image width and height must not exceed 16384 px"));
      }
      updateAppearance({ localBackgroundUrl: url, backgroundSource: "local" });
    } catch (error) {
      if (version === readVersion.current) notify(t("settings_background_image_invalid"),
        error instanceof Error ? error.message : String(error), "error");
    } finally {
      if (version === readVersion.current) setReading(false);
    }
  };
  const wallpaper = source === "builtin" || source === "local";
  const options: { source: BackgroundSource; preset?: typeof builtinBackground; label: string; background?: string }[] = [
    { source: "system", label: text("默认背景", "Default background") },
    ...backgroundPresets.map(item => ({
      source: "builtin" as const, preset: item.id, label: text(item.name, item.english), background: builtinBackgrounds[item.id],
    })),
    { source: "solid", label: text("纯色", "Solid"), background: appearance.solidBackground },
    { source: "gradient", label: text("渐变", "Gradient"), background: appearance.gradientBackground },
    { source: "local", label: text("本地图片", "Local image"), background: photo ? 'url("' + photo + '")' : undefined },
  ];
  const scale = text("图片缩放", "Image fit");
  const position = text("图片位置", "Image position");

  return (
    <div className="background-fields">
      <div className="background-choices">
        {options.map(item => (
          <ToggleButton key={item.preset ?? item.source} className="background-choice" isDisabled={reading}
            isSelected={item.source === source && (!item.preset || item.preset === builtinBackground)}
            onPress={() => {
              if (item.source === "local" && !photo) return choose();
              updateAppearance({ backgroundSource: item.source, ...(item.preset ? { builtinBackground: item.preset } : {}) });
            }}>
            <span data-source={item.source} aria-hidden="true" style={{
              "--choice-background": item.background,
              "--choice-size": item.preset ? builtinBackgroundSizes[item.preset] : "cover",
            } as CSSProperties}>
              {item.source === "local" && (reading ? <Spinner size="sm" /> : !photo && <ImagePlus size={18} />)}
              <Check size={14} />
            </span>
            {item.source === "local" && reading ? text("正在读取…", "Loading…") : item.label}
          </ToggleButton>
        ))}
        <input type="file" ref={backgroundInput} className="visually-hidden" tabIndex={-1}
          aria-label={t("settings_background_image_choose")} accept=".png,.jpg,.jpeg,.bmp,.webp,image/png,image/jpeg,image/bmp,image/webp"
          onChange={event => {
            const file = event.currentTarget.files?.[0];
            event.currentTarget.value = "";
            if (file) void read(file);
          }} />
      </div>
      {source === "solid" && <section className="solid-fields">
        <h3>{text("背景色", "Background color")}</h3>
        <ColorControl color={appearance.solidBackground} label={text("背景色", "Background color")} text={text}
          onChange={solidBackground => updateAppearance({ solidBackground })} />
      </section>}
      {source === "gradient" && <GradientFields model={model} />}
      {source === "local" && <div className="photo-fields">
        <section>
          <h3>{scale}</h3>
          <Segments label={scale} value={appearance.backgroundScale} items={[
            { value: "cover", label: text("填充", "Cover") }, { value: "contain", label: text("适应", "Fit") },
            { value: "fill", label: text("拉伸", "Stretch") },
          ]} onChange={backgroundScale => updateAppearance({ backgroundScale })} />
        </section>
        {appearance.backgroundScale !== "fill" &&
          <Choice value={appearance.backgroundAlignment} caption={position} label={position} items={[
            { id: "center", label: text("居中", "Center") }, { id: "top", label: text("顶部", "Top") },
            { id: "bottom", label: text("底部", "Bottom") }, { id: "left", label: text("左侧", "Left") }, { id: "right", label: text("右侧", "Right") },
          ]} onChange={key => updateAppearance({ backgroundAlignment: key as BackgroundAlignment })} />}
        <div className="photo-actions">
          <Button size="sm" variant="secondary" isDisabled={reading} onPress={choose}><ImagePlus size={16} />{text("更换图片", "Replace image")}</Button>
          <Button size="sm" variant="ghost" isDisabled={reading} onPress={() => {
            updateAppearance({ localBackgroundUrl: undefined, backgroundSource: "system" });
          }}><Trash2 size={16} />{text("移除", "Remove")}</Button>
        </div>
      </div>}
      {source !== "system" && <div className="image-adjustments">
        <StyleSlider label={text("背景遮罩", "Overlay")} max={90} value={appearance.backgroundOverlay}
          change={backgroundOverlay => updateAppearance({ backgroundOverlay })} />
        {wallpaper && <>
          <StyleSlider label={text("背景模糊", "Blur")} unit=" px" max={36} value={appearance.backgroundBlur}
            change={backgroundBlur => updateAppearance({ backgroundBlur })} />
          <StyleSlider label={text("亮度", "Brightness")} min={30} max={170} value={appearance.backgroundBrightness}
            change={backgroundBrightness => updateAppearance({ backgroundBrightness })} />
          <StyleSlider label={text("对比度", "Contrast")} min={30} max={170} value={appearance.backgroundContrast}
            change={backgroundContrast => updateAppearance({ backgroundContrast })} />
          <StyleSlider label={text("饱和度", "Saturation")} max={200} value={appearance.backgroundSaturation}
            change={backgroundSaturation => updateAppearance({ backgroundSaturation })} />
        </>}
        {appearance.cardSurface !== "transparent" && <>
          <StyleSlider label={text("卡片不透明度", "Card opacity")} value={appearance.panelOpacity}
            change={panelOpacity => updateAppearance({ panelOpacity })} />
          {wallpaper && <StyleSlider label={text("卡片模糊", "Card blur")} unit=" px" max={40} value={appearance.panelBlur}
            change={panelBlur => updateAppearance({ panelBlur })} />}
        </>}
      </div>}
    </div>
  );
}
