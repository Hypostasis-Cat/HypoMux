import { Button, Chip, Disclosure } from "@heroui/react";
import { ArrowUpRight, Globe2, History, MapPin, Gauge, Compass } from "lucide-react";
import { useState } from "react";
import type { SteamCDNStatus, SteamRegion, SteamRegionReport } from "../platform/services";
import { desktopPlatform } from "../platform/desktop";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";
import { Panel } from "./ui/Surfaces";

// Localized labels follow Steam's loc_name keys. Cell numbers are read from
// the installed client's catalog and never hardcoded as a city mapping.
const cities: Record<string, [string, string]> = {
  cn_hongkong: ["香港", "Hong Kong"], cn_beijing: ["北京", "Beijing"], cn_shanghai: ["上海", "Shanghai"],
  cn_chengdu: ["成都", "Chengdu"], cn_guangzhou: ["广州", "Guangzhou"], cn_wuhan: ["武汉", "Wuhan"],
  cn_xian: ["西安", "Xi’an"], cn_harbin: ["哈尔滨", "Harbin"], cn_kunming: ["昆明", "Kunming"],
  cn_qingdao: ["青岛", "Qingdao"], cn_urumqi: ["乌鲁木齐", "Urumqi"], cn_zhengzhou: ["郑州", "Zhengzhou"],
  cn_changsha: ["长沙", "Changsha"], cn_suzhou: ["苏州", "Suzhou"], cn_hangzhou: ["杭州", "Hangzhou"],
  cn_ningbo: ["宁波", "Ningbo"], cn_nanjing: ["南京", "Nanjing"], cn_shenzhen: ["深圳", "Shenzhen"],
  cn_dongguan: ["东莞", "Dongguan"], cn_tianjin: ["天津", "Tianjin"], cn_chongqing: ["重庆", "Chongqing"],
  cn_shenyang: ["沈阳", "Shenyang"], cn_dalian: ["大连", "Dalian"], cn_nanning: ["南宁", "Nanning"],
  us_la: ["洛杉矶", "Los Angeles"], jp_tokyo: ["东京", "Tokyo"], jp_osaka: ["大阪", "Osaka"],
  tw_taipei: ["台北", "Taipei"], kr_seoul: ["首尔", "Seoul"], singapore: ["新加坡", "Singapore"],
};

function regionName(row: SteamRegion | undefined, cell: number, en: boolean) {
  if (!cell) return en ? "Unknown" : "暂无记录";
  const key = row?.name;
  if (!key) return `Cell ${cell}`;
  return cities[key]?.[en ? 1 : 0] ?? key.split("_").map((s, i) =>
    i === 0 && s.length === 2 ? s.toUpperCase() : s.charAt(0).toUpperCase() + s.slice(1)).join(" ");
}

type Props = { status: SteamCDNStatus; report: SteamRegionReport; en: boolean };

export function SteamRegionPanel({ status, report, en }: Props) {
  const [trial, setTrial] = useState<{ cell: number; previous: number; after: number; label: string }>();
  const latest = report.regions.find(r => r.cell === report.latest);
  const pick = report.regions.find(r => r.cell === report.target);
  const comparable = report.regions.filter(r => r.samples >= 2 && r.median_mbps > 0).length >= 2;
  const matches = (status.entries ?? []).filter(e => e.region_cell && e.region_cell === report.target).length;
  const confirmed = trial && !!report.latest && Date.parse(report.latest_at) > trial.after &&
    (trial.cell ? report.latest === trial.cell : report.latest !== trial.previous);
  const name = (row: SteamRegion) => regionName(row, row.cell, en);
  const open = (row?: SteamRegion) => {
    setTrial({ cell: row?.cell ?? 0, previous: report.latest, label: row ? name(row) : "", after: Date.now() });
    void desktopPlatform.openURL("steam://settings/downloads");
  };
  const hint = report.state === "unavailable"
    ? (en ? "No readable Steam log. CDN selection works independently." : "未读到 Steam 下载日志，节点优选仍可独立运行。")
    : !pick ? (en ? "Keep downloading to collect at least two samples in a region." : "同一地区至少需要两条有效样本。继续下载即可积累记录。")
    : !comparable ? (en ? "Only one region has enough samples. Try a nearby region for comparison." : "仅一个地区有足够样本，可试用附近地区做对照。")
    : pick.cell === report.latest ? (en ? "Keep the latest region. No alternative is over 15% faster." : "建议保留最近地区，其他地区的历史中位数未高出 15%。")
    : (en ? "Try the suggested region in Steam. New sources refresh node scores automatically." : "可在 Steam 试用推荐地区，检测到换区后会重新评估节点。");
  const rows = (items: SteamRegion[], older = false) => items.map(row =>
    <li key={row.cell} data-suggested={!older && comparable && row.cell === report.target}>
      <span className="steam-region-name"><strong>{name(row)}</strong> <small>Cell {row.cell}</small></span>
      <span className="steam-region-speed">{row.samples ? <>{row.median_mbps.toFixed(1)} <small>Mbps</small></> : "—"}</span>
      <small>{row.samples}{en ? " samples" : " 条样本"} · {row.seen.slice(0, 10)}</small>
      {row.cell !== report.latest && row.name
        ? <Button variant="ghost" size="sm" aria-label={(en ? "Try " : "试用") + name(row)} onPress={() => open(row)}>
          {en ? "Try" : "试用"}<ArrowUpRight size={13} aria-hidden="true" />
        </Button>
        : !older && row.cell === report.latest && <Chip variant="soft" size="sm">{en ? "Latest" : "最近"}</Chip>}
    </li>);
  return <Panel className="steam-region tool-surface" aria-label={en ? "Download region" : "下载地区"}>
    <header>
      <h3><Globe2 size={16} aria-hidden="true" />{en ? "Download region" : "下载地区"}</h3>
      <Button size="sm" variant="secondary" onPress={() => open(pick?.cell !== report.latest && pick?.name ? pick : undefined)}>
        {en ? "Steam download settings" : "打开 Steam 下载设置"}<ArrowUpRight size={14} aria-hidden="true" />
      </Button>
    </header>
    {report.state !== "unavailable" && <dl className="steam-region-summary">
      <div>
        <dt><MapPin size={14} aria-hidden="true" />{en ? "Latest source" : "最近下载来源"}</dt>
        <dd>{regionName(latest, report.latest, en)}</dd>
      </div>
      <div data-suggested={comparable && !!pick}>
        <dt><Compass size={14} aria-hidden="true" />{comparable ? (en ? "Suggested region" : "推荐地区") : (en ? "Measured region" : "已有样本")}</dt>
        <dd>{pick ? name(pick) : "—"}</dd>
      </div>
      <div>
        <dt><Gauge size={14} aria-hidden="true" />{en ? "30-day median" : "近 30 天中位数"}</dt>
        <dd>{pick ? <>{pick.median_mbps.toFixed(1)} <small>Mbps</small></> : "—"}</dd>
      </div>
    </dl>}
    <p>{hint}</p>
    <NoticeTransition>
      {trial && <Notice intent={confirmed ? "success" : "info"}>{confirmed
        ? (en ? `New download source confirmed in ${regionName(latest, report.latest, en)}.` : `已从新下载记录确认来源为${regionName(latest, report.latest, en)}。`)
        : (en ? `In Steam → Settings → Downloads, choose ${trial.label || "a nearby region"} and resume your download. HypoMux never edits Steam settings.`
          : `请在 Steam → 设置 → 下载 → 下载地区选择${trial.label || "附近地区"}，继续下载后查看来源。HypoMux 不会代改设置。`)}</Notice>}
    </NoticeTransition>
    {status.enabled && !!pick && <small>{!status.region_supported ? (en ? "Update the Core to link regions to nodes." : "更新核心后可联动地区与节点。")
      : status.region_target !== report.target ? (en ? "Waiting for Core sync" : "等待核心同步地区")
      : (en ? `${matches} verified matches · ${status.region_switches ?? 0} switches to matching nodes this session`
        : `已验证匹配节点 ${matches} 个 · 本轮切到匹配节点 ${status.region_switches ?? 0} 次`)}</small>}
    {(report.regions.length > 0 || !!report.history?.length) && <Disclosure className="steam-region-history">
      <Disclosure.Heading level={4}>
        <Disclosure.Trigger>
          <History size={15} aria-hidden="true" />{en ? "Region history and sample counts" : "各地区表现与样本数"}
          <Disclosure.Indicator />
        </Disclosure.Trigger>
      </Disclosure.Heading>
      <Disclosure.Content><Disclosure.Body>
        {!!report.regions.length && <>
          <p>{en ? "30 days · median of download run medians. Steam reports client-wide rates. Network and drive conditions may vary." : "近 30 天按下载段取中位数再汇总。Steam 记录的是客户端总速率，线路和磁盘负载可能不同。"}</p>
          <ul>{rows(report.regions)}</ul>
        </>}
        {!!report.history?.length && <>
          <p>{en ? "31–90 days ago · reference only" : "31 至 90 天前 · 仅供参考，不参与优选"}</p>
          <ul>{rows(report.history, true)}</ul>
        </>}
      </Disclosure.Body></Disclosure.Content>
    </Disclosure>}
  </Panel>;
}
