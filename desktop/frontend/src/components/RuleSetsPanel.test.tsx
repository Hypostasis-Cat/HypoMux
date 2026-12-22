// @vitest-environment jsdom
import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RuleSetsPanel } from "./RuleSetsPanel";
import { appServices, type RuleSet, type RuleSetSnapshot } from "../platform/services";
import { LanguageProvider } from "../i18n/i18n";

vi.mock("../platform/services", async (importOriginal) => {
  const original = await importOriginal<typeof import("../platform/services")>();
  return {
    ...original,
    appServices: {
      ...original.appServices,
      ruleSets: {
        list: vi.fn(),
        entries: vi.fn(),
        save: vi.fn(),
        update: vi.fn(),
      },
    },
  };
});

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
