// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { AppShell } from "./AppShell";
import { usePageActive } from "./PageActivity";
import type { AppPage } from "./CompactNavigation";

vi.mock("../material/useCardGlowField", () => ({ useCardGlowField: () => {} }));
vi.mock("../../theme/appearance.store", () => ({ useAppearance: () => ({ resolvedMode: "light", update: vi.fn() }) }));
vi.mock("./TitleBar", () => ({
  TitleBar: ({ collapsed, onToggle }: { collapsed: boolean; onToggle: () => void }) => (
    <button className="sidebar-toggle" aria-expanded={!collapsed} onClick={onToggle}>Menu</button>
  ),
}));
vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
afterEach(() => {
  cleanup();
  localStorage.removeItem("hypomux.sidebar");
  vi.unstubAllGlobals();
});

function DraftPage({ page }: { page: AppPage }) {
  const [draft, setDraft] = useState("");
  const active = usePageActive();
  return <div data-testid={page} data-active={active} style={{ overflow: "auto", height: 100 }}>
    <input aria-label={`${page} draft`} value={draft} onChange={event => setDraft(event.target.value)} />
  </div>;
}

it("mounts pages on demand and preserves drafts, scroll and DOM identity across navigation", () => {
  const shell = (page: AppPage) => <AppShell page={page} onPageChange={() => {}} pageDirection="forward" animatePage renderPage={item => <DraftPage page={item} />} />;
  const view = render(shell("routing"));
  expect(screen.queryByTestId("settings")).toBeNull();
  const draft = screen.getByRole("textbox", { name: "routing draft" });
  const scroller = screen.getByTestId("routing");
  fireEvent.change(draft, { target: { value: "unfinished.exe" } });
  scroller.scrollTop = 240;
  view.rerender(shell("settings"));
  expect(screen.queryByRole("textbox", { name: "routing draft" })).toBeNull();
  expect(scroller.dataset.active).toBe("false");
  view.rerender(shell("routing"));
  expect(screen.getByRole("textbox", { name: "routing draft" })).toBe(draft);
  expect((draft as HTMLInputElement).value).toBe("unfinished.exe");
  expect(scroller.scrollTop).toBe(240);
  expect(scroller.dataset.active).toBe("true");
  expect(screen.getByTestId("settings").dataset.active).toBe("false");
});

it("keeps Select All in a copyable surface and leaves native editing alone", () => {
  render(<AppShell page="about" onPageChange={() => {}} pageDirection="forward" animatePage={false}>
    <p>Navigation and help</p>
    <div tabIndex={0} data-copyable>Read <b>this log</b></div>
    <input aria-label="Search" />
  </AppShell>);
  const select = (target: Element) => fireEvent.keyDown(target, { key: "a", ctrlKey: true });
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  expect(select(document.body)).toBe(false);
  expect(selection.toString()).toBe("");
  expect(select(screen.getByText("this log"))).toBe(false);
  expect(selection.toString()).toBe("Read this log");
  expect(select(screen.getByRole("textbox"))).toBe(true);
  selection.removeAllRanges();
});

it("keeps navigation keyboard accessible without stealing modal shortcuts", () => {
  const jump = vi.fn();
  render(<AppShell page="home" onPageChange={jump} pageDirection="forward" animatePage={false} />);
  const home = screen.getByRole("button", { name: "Aggregate" });
  expect(home.getAttribute("aria-current")).toBe("page");
  home.focus();
  fireEvent.keyDown(home, { key: "ArrowDown" });
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Connections" }));
  fireEvent.keyDown(window, { ctrlKey: true, key: "3" });
  expect(jump).toHaveBeenCalledWith("routing");
  const dialog = document.createElement("div");
  dialog.setAttribute("aria-modal", "true");
  document.body.appendChild(dialog);
  try {
    fireEvent.keyDown(window, { ctrlKey: true, key: "1" });
    expect(jump).toHaveBeenCalledTimes(1);
  } finally {
    dialog.remove();
  }
});

it("retains each desktop navigation button and does not rerender workspaces on consecutive toggles", () => {
  vi.stubGlobal("innerWidth", 1120);
  const renderPage = vi.fn((item: AppPage) => <DraftPage page={item} />);
  const mount = () => render(<AppShell page="routing" onPageChange={vi.fn()} pageDirection="forward" animatePage={false} renderPage={renderPage} />);
  const view = mount();
  const menu = screen.getByRole("button", { name: "Menu" });
  const routing = screen.getByRole("button", { name: "Routing" });
  const icon = routing.querySelector("svg");
  const about = screen.getByRole("button", { name: "About" });
  const initial = renderPage.mock.calls.length;
  expect(menu.getAttribute("aria-expanded")).toBe("true");
  for (let i = 0; i < 5; i++) {
    fireEvent.click(menu);
    expect(routing.querySelector("svg")).toBe(icon);
    expect(screen.getByRole("button", { name: "About" })).toBe(about);
    expect(menu.getAttribute("aria-expanded")).toBe(String(i % 2 === 1));
  }
  expect(renderPage.mock.calls).toHaveLength(initial);
  expect(localStorage.getItem("hypomux.sidebar")).toBe("compact");
  view.unmount();
  mount();
  expect(screen.getByRole("button", { name: "Menu" }).getAttribute("aria-expanded")).toBe("false");
});

it("dismisses the narrow menu without overwriting the desktop preference", () => {
  vi.stubGlobal("innerWidth", 640);
  localStorage.setItem("hypomux.sidebar", "expanded");
  const navigate = vi.fn();
  render(<AppShell page="home" onPageChange={navigate} pageDirection="forward" animatePage={false}>
    <button>Content</button>
  </AppShell>);
  const menu = screen.getByRole("button", { name: "Menu" });
  const expanded = () => menu.getAttribute("aria-expanded");
  expect(expanded()).toBe("false");
  fireEvent.click(menu);
  expect(expanded()).toBe("true");
  fireEvent.keyDown(screen.getByRole("button", { name: "About" }), { key: "Escape" });
  expect(expanded()).toBe("false");
  expect(document.activeElement).toBe(menu);
  fireEvent.click(menu);
  fireEvent.pointerDown(screen.getByRole("button", { name: "Content" }));
  expect(expanded()).toBe("false");
  fireEvent.click(menu);
  fireEvent.click(screen.getByRole("button", { name: "About" }));
  expect(navigate).toHaveBeenCalledWith("about");
  expect(expanded()).toBe("false");
  vi.stubGlobal("innerWidth", 960);
  fireEvent.resize(window);
  expect(expanded()).toBe("true");
  expect(localStorage.getItem("hypomux.sidebar")).toBe("expanded");
});
