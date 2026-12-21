import { Button, Card, Label, ListBox, Modal, Radio, RadioGroup, Select, Slider, Surface } from "@heroui/react";
import { AppWindow, Type } from "lucide-react";
import { DialogBackdrop } from "../../components/ui/Surfaces";
import { Toggle } from "../../components/ui/Toggle";
import type { SurfaceStyle } from "../../theme/appearance.types";
import { Choice } from "../../components/ui/Choice";
import { Segments } from "../../components/ui/Segments";
import { accentColours } from "../../theme/appearance.presets";
import type { InterfaceFont } from "../../theme/appearance.types";
import { matchingTheme, themeOptions, themePatch } from "../../theme/palette";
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
  const { appearance, updateAppearance, text } = model;
  const theme = matchingTheme(appearance);
  const fontLabel = text("界面字体", "Font family");
  return (
    <div className="theme-fields">
      <Select className="hm-choice palette-select" value={theme?.id ?? null}
        placeholder={text("自定义", "Custom")} onChange={key => {
          const option = themeOptions.find(item => item.id === key);
          if (option) updateAppearance(themePatch(option));
        }}>
        <Label>{text("主题预设", "Theme")}</Label>
        <Select.Trigger>
          <span className="palette-dot" aria-hidden="true" />
          <Select.Value>{() => theme ? text(theme.zh, theme.en) : text("自定义", "Custom")}</Select.Value>
          <Select.Indicator />
        </Select.Trigger>
        <Select.Popover className="hm-choice-popover">
          <ListBox>
            {themeOptions.map(item => (
              <ListBox.Item key={item.id} id={item.id} textValue={text(item.zh, item.en)}>
                <span className="palette-dot" style={{ background: "linear-gradient(130deg," + accentColours[item.id] + " 20%," + item.uploadColor + ")" }} />
                <Label>{text(item.zh, item.en)}</Label>
                <ListBox.ItemIndicator />
              </ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
      <AccentPicker model={model} />
      <StyleSlider label={text("底色浓度", "Base tint")} value={appearance.baseChroma} className="neutral-tint"
        change={baseChroma => updateAppearance({ baseChroma })} />
      <Choice label={fontLabel} caption={fontLabel} icon={<Type size={16} />} value={appearance.fontFamily}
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

function SurfacePicker({ label, value, onChange, text }: {
  label: string;
  value: SurfaceStyle;
  onChange: (value: SurfaceStyle) => void;
  text: StyleModel["text"];
}) {
  const items: [SurfaceStyle, string][] = [
    ["default", text("默认", "Default")], ["secondary", text("次级", "Secondary")],
    ["tertiary", text("三级", "Tertiary")], ["transparent", text("透明", "Clear")],
  ];
  return (
    <RadioGroup className="surface-choices" orientation="horizontal" value={value}
      onChange={key => onChange(key as SurfaceStyle)}>
      <Label>{label}</Label>
      {items.map(([id, name]) => (
        <Radio key={id} value={id} aria-label={name}>
          <Radio.Content>
          <Surface variant={id} className="surface-swatch">
            <Radio.Control><Radio.Indicator /></Radio.Control>
            <Label>{name}</Label>
          </Surface>
          </Radio.Content>
        </Radio>
      ))}
    </RadioGroup>
  );
}

export function SurfaceFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
  const backdropTitle = text("弹窗遮罩", "Modal backdrop");
  return (
    <div className="surface-fields">
      <SurfacePicker label={text("工作区材质", "Workspace surface")} value={appearance.workspaceSurface}
        onChange={workspaceSurface => updateAppearance({ workspaceSurface })} text={text} />
      <SurfacePicker label={text("卡片材质", "Card surface")} value={appearance.cardSurface}
        onChange={cardSurface => updateAppearance({ cardSurface })} text={text} />
      <section className="backdrop-options">
        <h3>{backdropTitle}</h3>
        <div>
          <Segments label={backdropTitle} value={appearance.dialogBackdrop} items={[
            { value: "opaque", label: text("遮暗", "Dim") },
            { value: "blur", label: text("模糊", "Blur") },
            { value: "transparent", label: text("透明", "Clear") },
          ]} onChange={dialogBackdrop => updateAppearance({ dialogBackdrop })} />
          <Modal>
            <Button size="sm" variant="secondary"><AppWindow size={15} />{text("预览弹窗", "Preview modal")}</Button>
            <DialogBackdrop>
              <Modal.Container size="sm" placement="center">
                <Modal.Dialog>
                  <Modal.CloseTrigger />
                  <Modal.Header><Modal.Heading>{text("弹窗预览", "Modal preview")}</Modal.Heading></Modal.Header>
                  <Modal.Body>
                    <Card variant={appearance.cardSurface}>
                      <Card.Header>
                        <Card.Title>{text("当前卡片材质", "Current card surface")}</Card.Title>
                        <Card.Description>{text("这里可以对照卡片、弹窗和背后的工作区。", "Compare the card, dialog and workspace behind it.")}</Card.Description>
                      </Card.Header>
                    </Card>
                  </Modal.Body>
                  <Modal.Footer><Button size="sm" slot="close">{text("完成", "Done")}</Button></Modal.Footer>
                </Modal.Dialog>
              </Modal.Container>
            </DialogBackdrop>
          </Modal>
        </div>
      </section>
      <div className="surface-toggles">
        <Toggle label={text("表单描边", "Field borders")} checked={appearance.fieldOutline}
          onChange={fieldOutline => updateAppearance({ fieldOutline })}>{text("表单描边", "Field borders")}</Toggle>
        <Toggle label={text("悬停光效", "Card glow")} checked={appearance.cardGlow} disabled={appearance.motion === "off"}
          onChange={cardGlow => updateAppearance({ cardGlow })}>{text("悬停光效", "Card glow")}</Toggle>
      </div>
    </div>
  );
}

export function DisplayFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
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
      <section>
        <h3>{text("上传曲线颜色", "Upload color")}</h3>
        <ColorControl label={text("上传曲线颜色", "Upload color")} color={appearance.uploadColor} text={text}
          onChange={uploadColor => updateAppearance({ uploadColor })} />
      </section>
      <StyleSlider label={text("曲线填充浓度", "Chart fill")} value={appearance.chartFill}
        change={chartFill => updateAppearance({ chartFill })} />
      <Toggle label={text("速率使用等宽数字", "Monospaced speeds")} checked={appearance.monospaceNumbers}
        onChange={monospaceNumbers => updateAppearance({ monospaceNumbers })}>
        {text("速率使用等宽数字", "Monospaced speeds")}
      </Toggle>
    </div>
  );
}
