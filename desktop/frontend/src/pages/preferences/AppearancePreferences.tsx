import { Button, Tab } from "@fluentui/react-components";
import { Delete20Regular, Image20Regular } from "@fluentui/react-icons";
import { accentColours } from "../../theme/appearance.presets";
import { backgroundService } from "../../theme/background.service";
import { backgroundPresets, builtinBackgrounds, builtinBackgroundSizes } from "../../theme/wallpaper";
import type { AccentPreset, AppearanceMode, MotionMode, PanelMaterial, WindowMaterial } from "../../theme/appearance.types";
import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow, SettingTabs, SettingDropdown, SettingSlider } from "./Fields";

export function AppearancePreferences({ appearance: model }: Pick<Preferences, "appearance">) {
  const {
    text, backgroundInput, notify, t, appearance, updateAppearance,
  } = model;

  return (
    <>
      <SettingGroup title={text("主题与颜色", "Theme and color")}>
        <SettingRow title={t("settings_theme")} description={t("settings_theme_hint")}>
          <SettingTabs
            selectedValue={appearance.mode}
            onChange={(value) => updateAppearance({ mode: value as AppearanceMode })}
          >
            {(["system", "light", "dark"] as const).map(mode => <Tab key={mode} value={mode}
              className="settings-theme-option" aria-label={t(mode === "system" ? "settings_theme_auto" : mode === "light" ? "settings_theme_light" : "settings_theme_dark")}>
              <span className={`settings-theme-preview is-${mode}`} aria-hidden="true"><i /><span><i /><i /><i /></span></span>
              <span>{t(mode === "system" ? "settings_theme_auto" : mode === "light" ? "settings_theme_light" : "settings_theme_dark")}</span>
            </Tab>)}
          </SettingTabs>
        </SettingRow>
        <SettingRow title={t("settings_theme_color")} description={t("settings_theme_color_hint")}>
          <div className="accent-row settings-accent-row">
            {(Object.keys(accentColours) as Exclude<AccentPreset, "custom">[]).map((name) => (
              <button
                key={name}
                className={`accent-swatch${appearance.accentPreset === name ? " is-active" : ""}`}
                style={{ "--swatch": accentColours[name] } as React.CSSProperties}
                aria-label={`${t("settings_theme_color")} ${name}`}
                aria-pressed={appearance.accentPreset === name}
                onClick={() => updateAppearance({ accentPreset: name })}
              />
            ))}
            <input
              className="accent-input"
              type="color"
              value={appearance.customAccent}
              aria-label={t("settings_theme_color_custom")}
              onChange={(event) => updateAppearance({ customAccent: event.target.value, accentPreset: "custom" })}
            />
          </div>
        </SettingRow>
      </SettingGroup>
      <SettingGroup title={text("背景", "Background")}>
        <SettingRow title={text("主题背景", "Theme background")} description={text("选择默认背景、内置预设或自己的图片，点击即刻应用。", "Choose the default, a preset, or your own image. Changes apply immediately.")}>
          <div className="background-preset-picker">
            <div className="background-preset-grid">
              <button type="button" className="background-preset-card"
                aria-pressed={appearance.backgroundSource === "system"}
                onClick={() => updateAppearance({ backgroundSource: "system" })}>
                <span className="background-preset-art background-preset-default" aria-hidden="true" />
                <strong>{text("默认背景", "Default background")}</strong>
                <small>{text("简洁原生 · 跟随主题", "Native simplicity · follows theme")}</small>
              </button>
              {backgroundPresets.map((preset) => (
                <button type="button" key={preset.id} className="background-preset-card"
                  aria-pressed={appearance.backgroundSource === "builtin" && appearance.builtinBackground === preset.id}
                  onClick={() => updateAppearance({
                    backgroundSource: "builtin", builtinBackground: preset.id,
                    ...(preset.id === "soft-bloom" ? { panelOpacity: 72 } : {}),
                  })}>
                  <span className="background-preset-art" aria-hidden="true" style={{ background: builtinBackgrounds[preset.id], backgroundSize: builtinBackgroundSizes[preset.id] }} />
                  <strong>{text(preset.name, preset.english)}</strong>
                  <small>{text(preset.description, preset.englishDescription)}</small>
                </button>
              ))}
              <div className="background-custom-tile">
              <button type="button" className="background-preset-card"
                aria-pressed={appearance.backgroundSource === "local"}
                onClick={() => appearance.localBackgroundUrl
                  ? updateAppearance({ backgroundSource: "local" })
                  : backgroundInput.current?.click()}>
                <span className="background-preset-art background-preset-custom" aria-hidden="true"
                  style={appearance.localBackgroundUrl ? { backgroundImage: `url("${appearance.localBackgroundUrl}")` } : undefined}>
                  {!appearance.localBackgroundUrl && <Image20Regular />}
                </span>
                <strong>{text("自定义图片", "Custom image")}</strong>
                <small>{text("上传喜欢的图片作为背景", "Use a picture of your own")}</small>
              </button>
            {appearance.localBackgroundUrl && <div className="background-custom-actions">
              <Button size="small" icon={<Image20Regular />} aria-label={text("更换图片", "Replace image")} title={text("更换图片", "Replace image")} onClick={() => backgroundInput.current?.click()} />
              <Button size="small" icon={<Delete20Regular />} aria-label={text("移除图片", "Remove image")} title={text("移除图片", "Remove image")} onClick={() => {
                backgroundService.release(appearance.localBackgroundUrl);
                updateAppearance({ localBackgroundUrl: undefined, ...(appearance.backgroundSource === "local" ? { backgroundSource: "system" as const } : {}) });
              }} />
            </div>}
              </div>
            </div>
            <input
              ref={backgroundInput}
              className="visually-hidden"
              type="file"
              tabIndex={-1}
              aria-label={t("settings_background_image_choose")}
              accept=".png,.jpg,.jpeg,.bmp,.webp,image/png,image/jpeg,image/bmp,image/webp"
              onChange={async (event) => {
                const file = event.target.files?.[0];
                if (!file) return;
                try {
                  const dataURL = await backgroundService.fromFile(file);
                updateAppearance({
                  localBackgroundUrl: dataURL,
                  backgroundSource: "local",
                });
                } catch (error) {
                  notify(t("settings_background_image_invalid"), String(error), "error");
                } finally {
                  event.target.value = "";
                }
              }}
            />
          </div>
        </SettingRow>
      </SettingGroup>
      <SettingGroup title={text("材质与动效", "Materials and motion")}>
        <SettingRow
          title={text("窗口背景材质", "Window background material")}
          description={text("Mica 柔化标题栏与侧栏的背景；纯色保留主题底色，关闭磨砂。", "Mica softens the title bar and sidebar background. Solid keeps the theme colors without frosting.")}
        >
          <SettingDropdown
            value={appearance.material}
            options={[
              { value: "mica", label: "Mica" },
              { value: "solid", label: text("纯色", "Solid") },
            ]}
            onChange={(value) => updateAppearance({ material: value as WindowMaterial })}
          />
        </SettingRow>
        <SettingRow
          title={text("界面动效", "Interface motion")}
          description={text(
            "控制页面与控件的过渡，自动遵循系统的减少动态效果设置。",
            "Page and control transitions respect your system’s reduced motion setting.",
          )}
        >
          <SettingDropdown
            value={appearance.motion}
            options={[
              { value: "standard", label: text("完整动效", "Full motion") },
              { value: "reduced", label: text("适中动画", "Moderate motion") },
              { value: "off", label: text("关闭动效", "Off") },
            ]}
            onChange={(value) => updateAppearance({ motion: value as MotionMode })}
          />
        </SettingRow>
        <SettingRow
          title={text("卡片材质", "Card material")}
          description={text(
            "适用于背景预设和自定义图片，选择高斯磨砂或清晰卡片。",
            "Choose frosted or clear cards over a preset or custom image.",
          )}
        >
          <SettingDropdown
            value={appearance.panelMaterial}
            disabled={appearance.backgroundSource !== "local" && appearance.backgroundSource !== "builtin"}
            options={[
              { value: "blur", label: text("高斯磨砂", "Gaussian frost") },
              { value: "solid", label: text("纯色卡片", "Solid cards") },
            ]}
            onChange={(value) => updateAppearance({ panelMaterial: value as PanelMaterial })}
          />
        </SettingRow>
        <SettingRow
          title={text("磨砂强度", "Frost strength")}
          description={text(
            "使用高斯磨砂时，数值越高，卡片后的背景越柔和。",
            "With frosted cards, higher values soften the background behind them.",
          )}
        >
          <div className="slider-value">
            <SettingSlider
              min={0}
              max={40}
              value={appearance.panelBlur}
              valueText={`${appearance.panelBlur}px`}
              disabled={(appearance.backgroundSource !== "local" && appearance.backgroundSource !== "builtin") || appearance.panelMaterial !== "blur"}
              onChange={(value) => updateAppearance({ panelBlur: value })}
            />
            <span>{appearance.panelBlur}px</span>
          </div>
        </SettingRow>
        <SettingRow title={t("settings_content_card_opacity")} description={text("适用于预设和自定义背景；提高不透明度可增强文字可读性。", "Available with presets and custom backgrounds. Higher opacity improves text readability.")}>
          <div className="slider-value">
            <SettingSlider
              min={0}
              max={100}
              value={appearance.panelOpacity}
              valueText={`${appearance.panelOpacity}%`}
              disabled={appearance.backgroundSource !== "local" && appearance.backgroundSource !== "builtin"}
              onChange={(value) => updateAppearance({ panelOpacity: value })}
            />
            <span>{appearance.panelOpacity}%</span>
          </div>
        </SettingRow>
      </SettingGroup>
    </>
  );
}
