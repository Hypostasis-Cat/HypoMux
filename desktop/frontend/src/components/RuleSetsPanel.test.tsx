// @vitest-environment jsdom
import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RuleSetsPanel } from "./RuleSetsPanel";
import { appServices, type RuleSet, type RuleSetSnapshot } from "../platform/services";
import { LanguageProvider } from "../i18n/i18n";

vi.mock("../platform/services", async (importOriginal) => {
  const original = await importOriginal<typeof import("../platform/services")>();
  return {
    ...original,
    appServices: {
      ...original.appServices,
      settings: { get: async () => ({ language: "zh" }) },
      ruleSets: {
        list: vi.fn(),
        entries: vi.fn(),
        lookup: vi.fn(),
        save: vi.fn(),
        update: vi.fn(),
      },
    },
  };
});

beforeEach(() => localStorage.setItem("hypomux.language", "zh"));
afterEach(() => localStorage.removeItem("hypomux.language"));

const outbounds = [
  { id: "aggregation", label: "多卡聚合叠加" },
  { id: "direct", label: "直连" },
  { id: "nic_WLAN", label: "WLAN" },
];

const sample: RuleSet = {
  id: "steam-id",
  name: "Steam",
  url: "https://rules.example.test/steam.yaml",
  outbound: "direct",
  priority: 20,
  entry_count: 128,
  format: "clash-provider",
  updated_at: 1758000000,
};

const snapshot = (sets: RuleSet[], revision = "initial"): RuleSetSnapshot => ({ sets, revision });

const renderPanel = () =>
  render(
    <LanguageProvider>
      <RuleSetsPanel outbounds={outbounds} />
    </LanguageProvider>,
  );

async function chooseExit(name: RegExp, label: string) {
  fireEvent.click(await screen.findByRole("button", { name }));
  fireEvent.click(await screen.findByRole("option", { name: label }));
}

describe("RuleSetsPanel", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    if (typeof window.ResizeObserver === "undefined") {
      class ResizeObserverStub {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
      (window as unknown as { ResizeObserver: unknown }).ResizeObserver = ResizeObserverStub;
    }
    vi.mocked(appServices.ruleSets.entries).mockResolvedValue({ entries: [], total: 0, downloaded: false });
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([]));
    vi.mocked(appServices.ruleSets.save).mockImplementation(async (sets) => snapshot(sets, "saved"));
    vi.mocked(appServices.ruleSets.update).mockImplementation(async () => snapshot([sample], "updated"));
  });

  afterEach(() => cleanup());

  it("keeps the lookup above the list while waiting for the first snapshot", async () => {
    let finish!: (value: RuleSetSnapshot) => void;
    vi.mocked(appServices.ruleSets.list).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    renderPanel();
    const lookup = screen.getByRole("button", { name: "查询规则命中" });
    const heading = screen.getByRole("heading", { name: "已添加的订阅" });
    expect(lookup.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(lookup).toHaveProperty("disabled", true);
    await act(async () => finish(snapshot([])));
    expect(screen.getByRole("button", { name: "查询规则命中" })).toBe(lookup);
    expect(lookup).toHaveProperty("disabled", false);
    expect(screen.getByRole("heading", { name: "已添加的订阅" })).toBe(heading);
  });

  it("renders the empty state when no rule sets are configured", async () => {
    renderPanel();
    await waitFor(() => expect(screen.getByText("还没有规则集。在上方添加订阅地址即可按类别分流。")).toBeTruthy());
  });

  it("shows ingestion status for a fetched rule set", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    renderPanel();
    await waitFor(() => expect(screen.getAllByText("Steam")[0]).toBeTruthy());
    expect(screen.getByText(/128 条 · clash-provider/).textContent).toBeTruthy();
  });

  it("changes only one exit while preserving selection, download metadata and open contents", async () => {
    const row = { ...sample, interval_hours: 24, manual_first: true, content_sha256: "hash", etag: "latest" };
    const other = { ...sample, id: "two", name: "Two", outbound: "aggregation" };
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([row, other]));
    vi.mocked(appServices.ruleSets.entries).mockResolvedValue({ downloaded: true, total: 1, entries: [{ kind: "domain", value: "steam.test" }] });
    const onChanged = vi.fn();
    render(<LanguageProvider><RuleSetsPanel outbounds={outbounds} onChanged={onChanged} /></LanguageProvider>);
    fireEvent.click(await screen.findByRole("checkbox", { name: "选择订阅 Two" }));
    fireEvent.click(screen.getAllByRole("button", { name: "查看内容" })[0]);
    await screen.findByText("steam.test");
    await chooseExit(/Steam 的出口$/, "WLAN");
    await screen.findByText("出口已保存，下次启动 TUN 时生效。");
    expect(appServices.ruleSets.save).toHaveBeenCalledWith([{ ...row, outbound: "nic_WLAN" }, other], "initial");
    expect(appServices.ruleSets.update).not.toHaveBeenCalled();
    expect(onChanged).toHaveBeenCalledOnce();
    expect(screen.getByRole("button", { name: /Steam 的出口$/ }).textContent).toContain("WLAN");
    expect((screen.getByRole("checkbox", { name: "选择订阅 Two" }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText("steam.test")).toBeTruthy();
    expect(appServices.ruleSets.entries).toHaveBeenCalledOnce();
  });

  it("displays the launch binding until TUN starts with the new saved exit", async () => {
    const updated = snapshot([{ ...sample, outbound: "nic_WLAN" }], "next");
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(snapshot([sample])).mockResolvedValue(updated);
    vi.mocked(appServices.ruleSets.save).mockResolvedValueOnce({ ...updated, pending_restart: [sample.id], pinned_outbounds: { [sample.id]: "direct" } });
    const panel = (running: boolean) => <LanguageProvider><RuleSetsPanel running={running} outbounds={outbounds} /></LanguageProvider>;
    const view = render(panel(true));
    await chooseExit(/Steam 的出口$/, "WLAN");
    await screen.findByText("当前 TUN 绑定「直连」，重启 TUN 后切换到「WLAN」。");
    expect(screen.getByText("待重启 TUN")).toBeTruthy();
    view.rerender(panel(false));
    expect(screen.queryByText(/当前 TUN 绑定/)).toBeNull();
    view.rerender(panel(true));
    await screen.findByText("已发布");
    expect(screen.queryByText(/当前 TUN 绑定/)).toBeNull();
    expect(screen.queryByText("待重启 TUN")).toBeNull();
  });

  it("rechecks the launch binding after returning from another page without an observed stop", async () => {
    const saved = snapshot([{ ...sample, outbound: "nic_WLAN" }]);
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce({ ...saved, pending_restart: [sample.id], pinned_outbounds: { [sample.id]: "direct" } })
      .mockResolvedValue(saved);
    const panel = (active: boolean) => <LanguageProvider><RuleSetsPanel active={active} running outbounds={outbounds} /></LanguageProvider>;
    const view = render(panel(true));
    await screen.findByText(/当前 TUN 绑定/);
    view.rerender(panel(false));
    view.rerender(panel(true));
    await screen.findByText("已发布");
    expect(screen.queryByText(/当前 TUN 绑定/)).toBeNull();
    expect(appServices.ruleSets.list).toHaveBeenCalledTimes(2);
  });

  it("ignores an older background read while the current launch binding is still loading", async () => {
    let finishOld!: (next: RuleSetSnapshot) => void;
    let finishNew!: (next: RuleSetSnapshot) => void;
    const saved = snapshot([{ ...sample, outbound: "nic_WLAN" }]);
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(saved)
      .mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve; }))
      .mockImplementationOnce(() => new Promise(resolve => { finishNew = resolve; }));
    render(<LanguageProvider><RuleSetsPanel running outbounds={outbounds} /></LanguageProvider>);
    await screen.findByText("已发布");
    fireEvent.focus(window);
    fireEvent.focus(window);
    await act(async () => finishOld({ ...saved, pending_restart: [sample.id], pinned_outbounds: { [sample.id]: "direct" } }));
    expect(screen.queryByText(/当前 TUN 绑定/)).toBeNull();
    await act(async () => finishNew(snapshot([sample], "newer")));
    expect(screen.getByRole("button", { name: /Steam 的出口$/ }).textContent).toContain("直连");
  });

  it("locks inline choices while editing or saving, and keeps the old exit until save completes", async () => {
    let finish!: (result: RuleSetSnapshot) => void;
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.save).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    renderPanel();
    const picker = await screen.findByRole("button", { name: /Steam 的出口$/ }) as HTMLButtonElement;
    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    expect(picker.disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "取消编辑" }));
    await chooseExit(/Steam 的出口$/, "WLAN");
    expect(picker.disabled).toBe(true);
    expect(picker.textContent).toContain("直连");
    expect(appServices.ruleSets.save).toHaveBeenCalledOnce();
    finish(snapshot([{ ...sample, outbound: "nic_WLAN" }], "saved"));
    await waitFor(() => expect(picker.disabled).toBe(false));
    expect(picker.textContent).toContain("WLAN");
    expect(document.activeElement).toBe(picker);
  });

  it("leaves the user's new focus intact when a slow exit change completes", async () => {
    let finish!: (result: RuleSetSnapshot) => void;
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.save).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    renderPanel();
    await chooseExit(/Steam 的出口$/, "WLAN");
    const contents = screen.getByRole("button", { name: "查看内容" });
    act(() => contents.focus());
    await act(async () => finish(snapshot([{ ...sample, outbound: "nic_WLAN" }], "saved")));
    expect(document.activeElement).toBe(contents);
  });

  it("lets a disabled subscription leave an offline exit without enabling or downloading it", async () => {
    const offline = { ...sample, outbound: "nic_Offline", disabled: true };
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([offline]));
    renderPanel();
    const picker = await screen.findByRole("button", { name: /Steam 的出口$/ });
    expect(picker.textContent).toContain("Offline");
    fireEvent.click(picker);
    expect((await screen.findByRole("option", { name: /Offline/ })).getAttribute("aria-disabled")).toBe("true");
    fireEvent.click(screen.getByRole("option", { name: "直连" }));
    await screen.findByText("出口已保存，订阅仍处于禁用状态。");
    expect(appServices.ruleSets.save).toHaveBeenCalledWith([{ ...offline, outbound: "direct" }], "initial");
    expect(appServices.ruleSets.update).not.toHaveBeenCalled();
  });

  it("reloads the authoritative exit on conflict and never replays the selection", async () => {
    const newer = { ...sample, outbound: "aggregation" };
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(snapshot([sample])).mockResolvedValue(snapshot([newer], "newer"));
    vi.mocked(appServices.ruleSets.save).mockRejectedValueOnce(new Error("订阅版本冲突"));
    renderPanel();
    await chooseExit(/Steam 的出口$/, "WLAN");
    await screen.findByText(/订阅版本冲突/);
    expect(screen.getByRole("button", { name: /Steam 的出口$/ }).textContent).toContain("多卡聚合叠加");
    expect(appServices.ruleSets.save).toHaveBeenCalledOnce();
    await chooseExit(/Steam 的出口$/, "WLAN");
    await screen.findByText("出口已保存，下次启动 TUN 时生效。");
    expect(appServices.ruleSets.save).toHaveBeenLastCalledWith([{ ...sample, outbound: "nic_WLAN" }], "newer");
    expect(appServices.ruleSets.update).not.toHaveBeenCalled();
  });

  it("skips redundant changes and keeps batch exit selection explicit", async () => {
    const rows = [sample, { ...sample, name: "Two", id: "two" }];
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot(rows));
    renderPanel();
    await chooseExit(/Steam 的出口$/, "直连");
    fireEvent.click(screen.getByRole("checkbox", { name: "全选订阅" }));
    const apply = screen.getByRole("button", { name: "更换出口" }) as HTMLButtonElement;
    expect(apply.disabled).toBe(true);
    await chooseExit(/所选订阅的出口$/, "WLAN");
    expect(appServices.ruleSets.save).not.toHaveBeenCalled();
    fireEvent.click(apply);
    await screen.findByText("出口已保存。");
    expect(appServices.ruleSets.save).toHaveBeenCalledOnce();
    expect(appServices.ruleSets.save).toHaveBeenCalledWith(rows.map(row => ({ ...row, outbound: "nic_WLAN" })), "initial");
  });

  it("adds a rule set through the service and clears the draft", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([]));
    renderPanel();
    await waitFor(() => expect(screen.getByRole("button", { name: "添加规则集" })).toBeTruthy());
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: "Steam" } });
    fireEvent.change(screen.getByLabelText("订阅地址"), { target: { value: "https://rules.example.test/steam.yaml" } });
    fireEvent.click(screen.getByRole("button", { name: "添加规则集" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenCalled());
    const saved = vi.mocked(appServices.ruleSets.save).mock.calls[0][0] as RuleSet[];
    expect(saved[0].name).toBe("Steam");
    expect(saved[0].id).toBe("");
    expect(saved[0].priority).toBe(0);
  });

  it("reports update failures while keeping the existing rows", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.update).mockRejectedValue(new Error("订阅服务器返回状态码 500"));
    renderPanel();
    await waitFor(() => expect(screen.getByRole("button", { name: /立即更新/ })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: /立即更新/ }));
    await waitFor(() => expect(screen.getByText(/更新规则集失败：/)).toBeTruthy());
    expect(screen.getAllByText("Steam")[0]).toBeTruthy();
  });

  it("deletes a rule set after confirmation", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));

    renderPanel();
    await waitFor(() => expect(screen.getByRole("button", { name: /删除/ })).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: /删除/ }));
    expect(appServices.ruleSets.save).not.toHaveBeenCalled();
    const dialog = screen.getByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "确认删除" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenCalled());
    expect((vi.mocked(appServices.ruleSets.save).mock.calls[0][0] as RuleSet[]).length).toBe(0);

  });

  it("blocks writes after a list failure and allows retry without losing existing sets", async () => {
    vi.mocked(appServices.ruleSets.list).mockRejectedValueOnce(new Error("读取失败")).mockResolvedValue(snapshot([sample]));
    renderPanel();
    const retry = await screen.findByRole("button", { name: "重新读取规则集" });
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: "New" } });
    fireEvent.change(screen.getByLabelText("订阅地址"), { target: { value: "https://example.com/new" } });
    expect((screen.getByRole("button", { name: "添加规则集" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(retry);
    await screen.findAllByText("Steam");
    fireEvent.click(screen.getByRole("button", { name: "添加规则集" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenCalled());
    expect(vi.mocked(appServices.ruleSets.save).mock.calls[0][0].map(set => set.name)).toEqual(["Steam", "New"]);
  });

  it("rejects fractional and out-of-range priorities instead of silently changing them", async () => {
    renderPanel();
    await screen.findByText("还没有规则集。在上方添加订阅地址即可按类别分流。");
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: "New" } });
    fireEvent.change(screen.getByLabelText("订阅地址"), { target: { value: "https://example.com/new" } });
    for (const priority of ["1.5", "1000", "-1", "abc"]) {
      fireEvent.change(screen.getByLabelText("优先级"), { target: { value: priority } });
      expect(screen.getByText("请输入 0–999 的整数")).toBeTruthy();
      expect((screen.getByRole("button", { name: "添加规则集" }) as HTMLButtonElement).disabled).toBe(true);
    }
    expect(appServices.ruleSets.save).not.toHaveBeenCalled();
  });

  it("keeps the delete dialog and row when persistence fails", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.save).mockRejectedValue(new Error("磁盘写入失败"));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "删除" }));
    fireEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "确认删除" }));
    await screen.findByText("Error: 磁盘写入失败");
    expect(screen.getByRole("alertdialog")).toBeTruthy();
    expect(screen.getAllByText("Steam").length).toBeGreaterThan(0);
  });

  it("uses the revision returned by the last successful write for every action", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "禁用" }));
    await screen.findByRole("button", { name: "启用" });
    expect(appServices.ruleSets.save).toHaveBeenCalledWith([{ ...sample, disabled: true }], "initial");
    fireEvent.click(screen.getByRole("button", { name: "立即更新" }));
    await screen.findByRole("button", { name: "禁用" });
    expect(appServices.ruleSets.update).toHaveBeenCalledWith(sample.id, "saved");
    fireEvent.click(screen.getByRole("button", { name: "禁用" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenLastCalledWith([{ ...sample, disabled: true }], "updated"));
  });

  it("reloads after a stale write, preserves drafts and only retries on explicit confirmation", async () => {
    const concurrent = { ...sample, name: "Changed elsewhere" };
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(snapshot([sample])).mockResolvedValue(snapshot([concurrent], "next"));
    vi.mocked(appServices.ruleSets.save).mockRejectedValueOnce(new Error("分流规则已更改"));
    renderPanel();
    await screen.findByText("Steam");
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: "New" } });
    fireEvent.change(screen.getByLabelText("订阅地址"), { target: { value: "https://example.test/other.yaml" } });
    fireEvent.click(screen.getByRole("button", { name: "添加规则集" }));
    await screen.findByText("Changed elsewhere");
    expect(screen.getByDisplayValue("New")).toBeTruthy();
    expect(appServices.ruleSets.save).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "添加规则集" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenLastCalledWith([concurrent, expect.objectContaining({ name: "New" })], "next"));
  });

  it("requires a new delete confirmation after the subscription changed elsewhere", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(snapshot([sample]))
      .mockResolvedValue(snapshot([{ ...sample, name: "Renamed" }], "newer"));
    vi.mocked(appServices.ruleSets.save).mockRejectedValueOnce(new Error("订阅已更改"));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "删除" }));
    fireEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "确认删除" }));
    await screen.findByText("Renamed");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(appServices.ruleSets.save).toHaveBeenCalledTimes(1);
    expect(screen.getByText(/订阅已更改/)).toBeTruthy();
  });

  it("shows a busy indicator only on the requested action and ignores repeated clicks", async () => {
    let finish!: (result: RuleSetSnapshot) => void;
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.update).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    renderPanel();
    const button = await screen.findByRole("button", { name: "立即更新" });
    fireEvent.click(button);
    fireEvent.click(button);
    expect(appServices.ruleSets.update).toHaveBeenCalledTimes(1);
    expect(button.querySelector('[data-slot="spinner"]')).toBeTruthy();
    expect(screen.getByRole("button", { name: "删除" }).querySelector('[data-slot="spinner"]')).toBeNull();
    finish(snapshot([sample]));
    await waitFor(() => expect(button.hasAttribute("disabled")).toBe(false));
  });

  it("saves before downloading and keeps a retryable row when the first download fails", async () => {
    const pending = { ...sample, pending_download: true, entry_count: undefined };
    vi.mocked(appServices.ruleSets.save).mockResolvedValue(snapshot([pending], "assigned"));
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(snapshot([])).mockResolvedValue(snapshot([pending], "assigned"));
    vi.mocked(appServices.ruleSets.update).mockRejectedValueOnce(new Error("offline"));
    renderPanel();
    await screen.findByText("还没有规则集。在上方添加订阅地址即可按类别分流。");
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: sample.name } });
    fireEvent.change(screen.getByLabelText("订阅地址"), { target: { value: sample.url } });
    fireEvent.click(screen.getByRole("button", { name: "添加规则集" }));
    await screen.findByText(/订阅已保存，下载失败/);
    expect(appServices.ruleSets.update).toHaveBeenCalledWith(sample.id, "assigned");
    expect(screen.getByText("待下载")).toBeTruthy();
    expect(screen.getByRole("button", { name: "立即更新" })).toBeTruthy();
    expect(appServices.ruleSets.save).toHaveBeenCalledOnce();
  });

  it("edits in place and preserves the cache for a priority or schedule change", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([{ ...sample, interval_hours: 12 }]));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "编辑" }));
    expect(screen.getByText(/高于按当前顺序保存的全部手动规则/)).toBeTruthy();
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: "Games" } });
    fireEvent.change(screen.getByLabelText("间隔（小时）"), { target: { value: "8" } });
    fireEvent.click(screen.getByRole("checkbox", { name: "手动规则优先于此订阅" }));
    fireEvent.click(screen.getByRole("button", { name: "保存修改" }));
    await screen.findByText("Games");
    expect(appServices.ruleSets.save).toHaveBeenCalledWith([{ ...sample, name: "Games", interval_hours: 8, manual_first: true }], "initial");
    expect(appServices.ruleSets.update).not.toHaveBeenCalled();
  });

  it("keeps local edits after a conflict without reverting another client's URL", async () => {
    const newer = { ...sample, url: "https://example.test/new.yaml" };
    vi.mocked(appServices.ruleSets.list).mockResolvedValueOnce(snapshot([sample])).mockResolvedValue(snapshot([newer], "newer"));
    vi.mocked(appServices.ruleSets.save).mockRejectedValueOnce(new Error("stale revision"));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByLabelText("名称"), { target: { value: "My edit" } });
    fireEvent.click(screen.getByRole("button", { name: "保存修改" }));
    await screen.findByText(/已保留你修改的字段/);
    expect(screen.getByDisplayValue("My edit")).toBeTruthy();
    expect(screen.getByDisplayValue(newer.url)).toBeTruthy();
    expect(appServices.ruleSets.save).toHaveBeenCalledOnce();
    fireEvent.click(screen.getByRole("button", { name: "保存修改" }));
    await screen.findByText("My edit");
    expect(appServices.ruleSets.save).toHaveBeenLastCalledWith([expect.objectContaining({ name: "My edit", url: newer.url })], "newer");
    expect(appServices.ruleSets.update).not.toHaveBeenCalled();
  });

  it("downloads after changing a URL using the new edit revision", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "编辑" }));
    fireEvent.change(screen.getByLabelText("订阅地址"), { target: { value: "https://example.test/replaced" } });
    fireEvent.click(screen.getByRole("button", { name: "保存修改" }));
    await waitFor(() => expect(appServices.ruleSets.update).toHaveBeenCalledWith(sample.id, "saved"));
  });

  it("submits a single edit for a batch and asks before deleting it", async () => {
    const rows = [sample, { ...sample, id: "two", name: "Two" }];
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot(rows));
    renderPanel();
    fireEvent.click(await screen.findByRole("checkbox", { name: "全选订阅" }));
    fireEvent.click(screen.getByRole("button", { name: "批量禁用" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenCalledWith(rows.map(item => ({ ...item, disabled: true })), "initial"));
    fireEvent.click(screen.getByRole("checkbox", { name: "全选订阅" }));
    fireEvent.click(screen.getByRole("button", { name: "批量删除" }));
    expect(appServices.ruleSets.save).toHaveBeenCalledOnce();
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("Steam、Two");
    fireEvent.click(within(dialog).getByRole("button", { name: "确认删除" }));
    await waitFor(() => expect(appServices.ruleSets.save).toHaveBeenLastCalledWith([], "saved"));
  });

  it("continues the update queue after a failed row without silently replaying it", async () => {
    const rows = [sample, { ...sample, id: "two", name: "Two" }];
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot(rows));
    vi.mocked(appServices.ruleSets.update).mockRejectedValueOnce(new Error("test HTTP 500")).mockResolvedValueOnce(snapshot(rows));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "全部更新" }));
    await screen.findByText(/已检查 2 \/ 2 个订阅/);
    expect(vi.mocked(appServices.ruleSets.update).mock.calls).toEqual([[sample.id, "initial"], ["two", "initial"]]);
    expect(screen.getByText(/test HTTP 500/)).toBeTruthy();
  });

  it("distinguishes an unchanged refresh and a pending restart", async () => {
    const row = { ...sample, content_sha256: "same" };
    const saved = { ...snapshot([row]), pending_restart: [sample.id] };
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(saved);
    vi.mocked(appServices.ruleSets.update).mockResolvedValue(saved);
    render(<LanguageProvider><RuleSetsPanel running outbounds={outbounds} /></LanguageProvider>);
    await screen.findByText("待重启 TUN");
    fireEvent.click(screen.getByRole("button", { name: "立即更新" }));
    await screen.findByText("已检查，内容没有变化。");
  });

  it("explains a saved rule decision and clears it for a new destination", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.lookup).mockResolvedValue({ target: "login.example", outbound: "direct", manual: "login.example",
      winner: sample.id, matches: [{ id: sample.id, name: "Steam", kind: "domain_suffix", value: ".example", outbound: "direct", priority: 20 }] });
    renderPanel();
    fireEvent.click(await screen.findByText("查询规则命中"));
    const input = screen.getByLabelText("域名或 IP");
    fireEvent.change(input, { target: { value: "login.example" } });
    fireEvent.click(screen.getByRole("button", { name: "查询" }));
    await screen.findByText("login.example → 直连");
    expect(screen.getByText(/被覆盖的手动规则/)).toBeTruthy();
    expect(appServices.ruleSets.lookup).toHaveBeenCalledWith("login.example", "initial");
    fireEvent.change(input, { target: { value: "other.example" } });
    expect(screen.queryByText("login.example → 直连")).toBeNull();
  });

  it("notifies the parent after a subscription change", async () => {
    const onChanged = vi.fn();
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    render(<LanguageProvider><RuleSetsPanel outbounds={outbounds} onChanged={onChanged} /></LanguageProvider>);
    fireEvent.click(await screen.findByRole("button", { name: "立即更新" }));
    await waitFor(() => expect(onChanged).toHaveBeenCalledOnce());
  });
});

describe("RuleSetsPanel null tolerance", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });
  afterEach(() => cleanup());

  it("keeps writes locked when the agent returned no revision", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(null as unknown as RuleSetSnapshot);
    render(
      <LanguageProvider>
        <RuleSetsPanel outbounds={outbounds} />
      </LanguageProvider>,
    );
    expect(await screen.findByRole("button", { name: "重新读取规则集" })).toBeTruthy();
    expect((screen.getByRole("button", { name: "添加规则集" }) as HTMLButtonElement).disabled).toBe(true);
  });
});

describe("RuleSetsPanel contents", () => {
  afterEach(() => cleanup());
  it("opens, switches and collapses rule set contents explicitly", async () => {
    vi.clearAllMocks();
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample, { ...sample, id: "other-id", name: "Other" }]));
    vi.mocked(appServices.ruleSets.entries).mockResolvedValue({ entries: [], total: 0, downloaded: false });
    renderPanel();
    const buttons = await screen.findAllByRole("button", { name: "查看内容" });
    expect(screen.queryByRole("region", { name: "规则集内容" })).toBeNull();
    expect(appServices.ruleSets.entries).not.toHaveBeenCalled();
    fireEvent.click(buttons[0]);
    expect(screen.getByRole("button", { name: "收起内容" }).getAttribute("aria-expanded")).toBe("true");
    await waitFor(() => expect(appServices.ruleSets.entries).toHaveBeenLastCalledWith(sample.id, "", 0, 100));
    fireEvent.click(screen.getByRole("button", { name: "查看内容" }));
    expect(screen.getByRole("region", { name: "规则集内容" }).closest("li")?.textContent).toContain("Other");
    await waitFor(() => expect(appServices.ruleSets.entries).toHaveBeenLastCalledWith("other-id", "", 0, 100));
    fireEvent.click(screen.getByRole("button", { name: "收起内容" }));
    expect(screen.queryByRole("region", { name: "规则集内容" })).toBeNull();
    expect(screen.getAllByRole("button", { name: "查看内容" })).toHaveLength(2);
  });
  it("pages through large rule sets and resets the offset when the filter changes", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.entries).mockResolvedValue({
      entries: [{ kind: "domain_suffix", value: "steamcommunity.com" }], total: 101, downloaded: true,
    });
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "查看内容" }));
    const nav = await screen.findByRole("navigation", { name: "规则集内容分页" });
    expect(nav.querySelector("[data-slot=pagination-previous]")).toHaveProperty("disabled", true);
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    await screen.findByText("2 / 2");
    expect(appServices.ruleSets.entries).toHaveBeenLastCalledWith(sample.id, "", 100, 100);
    expect(screen.getByRole("button", { name: "下一页" })).toHaveProperty("disabled", true);
    fireEvent.change(screen.getByRole("searchbox", { name: "搜索规则集内容" }), { target: { value: "community" } });
    await screen.findByText("1 / 2");
    expect(appServices.ruleSets.entries).toHaveBeenLastCalledWith(sample.id, "community", 0, 100);
  });

  it("shows downloaded entries and filters through the service", async () => {
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    vi.mocked(appServices.ruleSets.entries).mockResolvedValue({ entries: [{ kind: "domain_suffix", value: "steamcommunity.com" }], total: 1, downloaded: true });
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "查看内容" }));
    await waitFor(() => expect(screen.getByText("steamcommunity.com")).toBeTruthy());
    expect(screen.getByText(sample.url)).toBeTruthy();
    fireEvent.change(screen.getByRole("searchbox", { name: "搜索规则集内容" }), { target: { value: "community" } });
    await waitFor(() => expect(appServices.ruleSets.entries).toHaveBeenLastCalledWith(sample.id, "community", 0, 100));
  });
  it("cancels deletion without saving", async () => {
    vi.clearAllMocks();
    vi.mocked(appServices.ruleSets.list).mockResolvedValue(snapshot([sample]));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "删除" }));
    fireEvent.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "取消" }));
    expect(appServices.ruleSets.save).not.toHaveBeenCalled();
  });
});
