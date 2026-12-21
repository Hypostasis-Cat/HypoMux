import { Button, Chip, Input, Label, Surface, TextField } from "@heroui/react";
import { ArrowDown, ArrowUp, EthernetPort, Power, RotateCw, Smartphone, Wifi } from "lucide-react";
import { useMemo, useState } from "react";
import { TrafficGraph } from "../../components/home/TrafficGraph";
import { Choice } from "../../components/ui/Choice";
import { Panel } from "../../components/ui/Surfaces";
import { Toggle } from "../../components/ui/Toggle";
import { resolveWallpaperBackground } from "../../theme/wallpaper";
import type { StyleModel } from "./ThemeFields";

export type PreviewView = "overview" | "controls";

const down = [30, 42, 45, 40, 49, 58, 54, 53, 46, 42, 50, 65, 70, 64, 69, 65, 55, 52, 56, 69, 78, 75, 71, 60, 57, 63, 77, 88, 82, 76, 86.4];
const up = [6, 9, 7, 7, 11, 14, 18, 17, 13, 11, 12, 15, 11, 10, 8, 11, 16, 19, 24, 19, 16, 18, 22, 17, 13, 10, 14, 17, 15, 11, 12.8];

function SpeedExample({ text, total }: { text: StyleModel["text"]; total: number }) {
  const [revision, setRevision] = useState(0);
  const samples = useMemo(() => {
    const now = Date.now();
    const scale = (total / 86.4) * (1024 ** 2);
    return down.map((value, i) => ({
      at: new Date(now + (i - 30) * 1000).toISOString(),
      links: {},
      download_bps: value * scale,
      upload_bps: up[i] * scale,
    }));
  }, [total]);
  return (
    <Panel className="demo-traffic">
      <header>
        <h3>{text("实时速率", "Throughput")}</h3>
        <Button size="sm" variant="ghost" className="demo-replay"
          aria-label={text("重播曲线", "Replay chart")} onPress={() => setRevision(key => key + 1)}>
          <RotateCw size={14} />{text("重播", "Replay")}
        </Button>
      </header>
      <div className="demo-speed">
        <span><ArrowDown size={18} aria-label={text("下载", "Download")} /><strong>{total.toFixed(1)}</strong>MB/s</span>
        <span><ArrowUp size={18} aria-label={text("上传", "Upload")} /><strong>{(total * 12.8 / 86.4).toFixed(1)}</strong>MB/s</span>
      </div>
      <TrafficGraph key={revision} samples={samples} seconds={30} />
    </Panel>
  );
}

// The examples never call platform services or mutate live adapter selections.
function Overview({ text }: { text: StyleModel["text"] }) {
  const [active, setActive] = useState([true, true, false]);
  const links = [
    { label: text("以太网", "Ethernet"), Icon: EthernetPort, speed: 52.1 },
    { label: "Wi-Fi", Icon: Wifi, speed: 34.3 },
    { label: text("USB 共享", "USB tethering"), Icon: Smartphone, speed: 16.5 },
  ];
  const total = links.reduce((sum, link, i) => sum + (active[i] ? link.speed : 0), 0);
  return (
    <>
      <SpeedExample text={text} total={total} />
      <Panel className="demo-links">
        <header>
          <h3>{text("网络链路", "Network links")}</h3>
          <Chip size="sm" color={total ? "success" : "default"} variant="soft">
            {active.filter(Boolean).length} / 3 {text("已启用", "enabled")}
          </Chip>
        </header>
        {links.map(({ label, Icon, speed }, i) => (
          <div className="demo-link" key={label}>
            <span><Icon size={17} aria-hidden="true" /></span>
            <strong>{label}</strong>
            <small>{active[i] ? speed.toFixed(1) + " MB/s" : "—"}</small>
            <Toggle label={text("预览", "Preview") + " " + label} checked={active[i]}
              onChange={checked => setActive(values => values.map((item, index) => i === index ? checked : item))} />
          </div>
        ))}
      </Panel>
    </>
  );
}

function Controls({ text }: { text: StyleModel["text"] }) {
  const [network, setNetwork] = useState("HypoMux");
  const [mode, setMode] = useState("auto");
  const [online, setOnline] = useState(true);
  const label = text("连接方式", "Connection mode");
  return (
    <>
      <Panel className="demo-form">
        <TextField value={network} onChange={setNetwork} maxLength={32}>
          <Label>{text("网络名称", "Network name")}</Label>
          <Input variant="secondary" placeholder="HypoMux" />
        </TextField>
        <Choice label={label} caption={label} value={mode} items={[
          { id: "auto", label: text("自动选择", "Automatic") },
          { id: "wifi", label: "Wi-Fi" }, { id: "wired", label: text("以太网", "Ethernet") },
        ]} onChange={setMode} />
      </Panel>
      <Panel className="demo-form demo-form-result">
        <header>
          <h3>{network || "HypoMux"}</h3>
          <Chip size="sm" variant="soft" color={online ? "success" : "default"}>
            {online ? text("已连接", "Connected") : text("已断开", "Offline")}
          </Chip>
        </header>
        <div className="demo-example-actions">
          <Button variant="secondary" size="sm" onPress={() => { setNetwork("HypoMux"); setOnline(true); setMode("auto"); }}>
            {text("重置示例", "Reset example")}
          </Button>
          <Button size="sm" onPress={() => setOnline(current => !current)}>
            <Power size={15} />{online ? text("断开", "Disconnect") : text("连接", "Connect")}
          </Button>
        </div>
      </Panel>
    </>
  );
}

export function StylePreview({ model, view }: { model: StyleModel; view: PreviewView }) {
  const { text, appearance } = model;
  const custom = appearance.backgroundSource !== "system";
  return (
    <Surface variant={appearance.workspaceSurface} className="builder-stage" role="region"
      aria-label={text("交互预览，仅使用示例数据", "Interactive preview with sample data")}>
      {custom && <div className="demo-wallpaper wallpaper-layer" aria-hidden="true">
        <div className="wallpaper-image" style={{ background: resolveWallpaperBackground(appearance) }} />
        <div className="wallpaper-overlay" />
      </div>}
      <div className="builder-demo" key={view} data-view={view}>
        {view === "overview" ? <Overview text={text} /> : <Controls text={text} />}
      </div>
    </Surface>
  );
}
