import { Button, Card, Description, Label, Modal, Radio, RadioGroup, Surface, Tooltip } from "@heroui/react";
import { AppWindow, Check, Layers, PanelsTopLeft, Square } from "lucide-react";
import { DialogBackdrop } from "../../components/ui/Surfaces";
import { Segments } from "../../components/ui/Segments";
import { backdropVariants, surfaceVariants, type BackdropStyle, type SurfaceStyle } from "../../theme/appearance.types";
import type { StyleModel } from "./ThemeFields";

function SurfacePicker({ label, hint, value, onChange, text, dark, sample: Sample }: {
  sample: typeof Surface | typeof Card;
  label: string;
  hint: string;
  value: SurfaceStyle;
  onChange: (value: SurfaceStyle) => void;
  text: StyleModel["text"];
  dark: boolean;
}) {
  const names: Record<SurfaceStyle, string> = {
    default: text("默认", "Default"),
    secondary: dark ? text("稍亮", "Lighter") : text("稍暗", "Darker"),
    tertiary: dark ? text("更亮", "Lightest") : text("更暗", "Darkest"),
    transparent: text("透明", "Clear"),
  };
  return (
    <RadioGroup className="surface-choices" orientation="horizontal" value={value}
      onChange={key => {
        const variant = surfaceVariants.find(id => id === key);
        if (variant) onChange(variant);
      }}>
      <Label>{label}</Label>
      <Description>{hint}</Description>
      {surfaceVariants.map(id => (
        <Radio key={id} value={id} aria-label={names[id]}>
          <Radio.Content>
            <Sample variant={id} className="surface-swatch">
              <Radio.Control><Radio.Indicator /></Radio.Control>
              <Label>{names[id]}</Label>
            </Sample>
          </Radio.Content>
        </Radio>
      ))}
    </RadioGroup>
  );
}

// Each shortcut is one undoable pair of existing HeroUI variants. Independent
// selections, wallpaper and the dialog backdrop remain available separately.
function SurfacePairs({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
  const pairs = [
    [text("简洁", "Simple"), Square, "default", "default",
      text("窗口和卡片都用默认底色", "Use the default window and card colors")],
    [text("突出卡片", "Lift cards"), PanelsTopLeft, "secondary", "default",
      model.resolvedMode === "dark" ? text("窗口稍亮，卡片保持深色", "Lighten the window and keep cards dark")
        : text("窗口稍暗，卡片保持浅色", "Darken the window and keep cards light")],
    [text("融入背景", "Blend in"), Layers, "transparent", "transparent",
      text("让「背景」中选的颜色或图片透出来", "Show the color or image chosen in Background")],
  ] as const;
  return (
    <div className="surface-pairs" role="group" aria-label={text("快速搭配", "Quick combinations")}>
      <h3>{text("快速搭配", "Quick combinations")}</h3>
      {pairs.map(([label, Icon, workspaceSurface, cardSurface, hint]) => {
        const active = appearance.workspaceSurface === workspaceSurface && appearance.cardSurface === cardSurface;
        const Glyph = active ? Check : Icon;
        return (
          <Tooltip key={label} delay={350} closeDelay={0}>
            <Button size="sm" variant={active ? "secondary" : "tertiary"} aria-pressed={active}
              onPress={() => updateAppearance({ workspaceSurface, cardSurface })}>
              <Glyph size={15} aria-hidden="true" />{label}
            </Button>
            <Tooltip.Content>{hint}</Tooltip.Content>
          </Tooltip>
        );
      })}
    </div>
  );
}

function BackdropControl({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text } = model;
  const names: Record<BackdropStyle, string> = {
    opaque: text("遮暗", "Dim"), blur: text("模糊", "Blur"), transparent: text("透明", "Clear"),
  };
  return (
    <Segments label={text("弹窗背后", "Modal backdrop")} value={appearance.dialogBackdrop}
      items={backdropVariants.map(value => ({ value, label: names[value] }))}
      onChange={dialogBackdrop => updateAppearance({ dialogBackdrop })} />
  );
}

export function SurfaceFields({ model }: { model: StyleModel }) {
  const { appearance, updateAppearance, text, resolvedMode } = model;
  const dark = resolvedMode === "dark";
  return (
    <div className="surface-fields">
      <SurfacePairs model={model} />
      <SurfacePicker sample={Surface} label={text("窗口底色", "Window surface")} dark={dark}
        hint={text("标题栏、侧栏和页面共用", "Title bar, sidebar and workspace")}
        value={appearance.workspaceSurface} onChange={workspaceSurface => updateAppearance({ workspaceSurface })} text={text} />
      <SurfacePicker sample={Card} label={text("卡片底色", "Card surface")} dark={dark}
        hint={text("图表、列表等内容区域", "Charts, lists and other content")}
        value={appearance.cardSurface} onChange={cardSurface => updateAppearance({ cardSurface })} text={text} />
      <section className="backdrop-options">
        <h3>{text("弹窗背后", "Modal backdrop")}</h3>
        <div>
          <BackdropControl model={model} />
          <Modal>
            <Button size="sm" variant="secondary"><AppWindow size={15} />{text("预览弹窗", "Preview modal")}</Button>
            <DialogBackdrop>
              <Modal.Container size="sm" placement="center">
                <Modal.Dialog>
                  <Modal.CloseTrigger />
                  <Modal.Header><Modal.Heading>{text("弹窗预览", "Modal preview")}</Modal.Heading></Modal.Header>
                  <Modal.Body>
                    <p>{text("切换下方选项，看看弹窗背后的页面。", "Switch options to compare the page behind this dialog.")}</p>
                    <BackdropControl model={model} />
                  </Modal.Body>
                  <Modal.Footer><Button size="sm" slot="close">{text("完成", "Done")}</Button></Modal.Footer>
                </Modal.Dialog>
              </Modal.Container>
            </DialogBackdrop>
          </Modal>
        </div>
      </section>
    </div>
  );
}
