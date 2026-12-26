// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { lazy, useState } from "react";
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

it("keeps the caption, rail and focused page in the same HeroUI surface when its wallpaper changes", () => {
  const shell = (image: string) => (
    <AppShell page="routing" onPageChange={vi.fn()} pageDirection="forward" animatePage={false}
      wallpaper={<div data-testid="wallpaper" data-image={image} />} renderPage={item => <DraftPage page={item} />} />
  );
  const { container, rerender } = render(shell("default"));
  const windowSurface = container.querySelector(".app-shell")!;
  const draft = screen.getByRole<HTMLInputElement>("textbox", { name: "routing draft" });
  fireEvent.change(draft, { target: { value: "unfinished.exe" } });
  draft.focus();
  screen.getByTestId("routing").scrollTop = 128;
  for (const image of ["local", "builtin", "default"]) {
    rerender(shell(image));
    expect(container.querySelector(".app-shell")).toBe(windowSurface);
    expect(screen.getByTestId("wallpaper").dataset.image).toBe(image);
    for (const selector of [".sidebar-toggle", ".sidebar", "#page-content", "[data-testid=wallpaper]"]) {
      expect(container.querySelector(selector)?.closest("[data-slot=surface]")).toBe(windowSurface);
    }
    expect(document.activeElement).toBe(draft);
    expect(draft.value).toBe("unfinished.exe");
    expect(screen.getByTestId("routing").scrollTop).toBe(128);
  }
});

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

it.each([true, false])("keeps cold navigation interruptible without exposing a loading page (reverse=%s)", async reverse => {
  let finish!: () => void;
  const moduleReady = new Promise<void>(resolve => { finish = resolve; });
  const Policy = lazy(async () => {
    await moduleReady;
    return { default: () => <DraftPage page="policy" /> };
  });
  const shell = (page: AppPage) => (
    <AppShell page={page} onPageChange={() => {}} pageDirection="forward" animatePage
      loading={<div>Loading workspace</div>} persistentPage="home" persistentChildren={<DraftPage page="home" />}
      renderPage={item => item === "policy" ? <Policy /> : <DraftPage page={item} />} />
  );
  const view = render(shell("home"));
  const viewport = view.container.querySelector("#page-content")!;
  const home = screen.getByTestId("home");
  view.rerender(shell("policy"));
  expect(screen.queryByText("Loading workspace")).toBeNull();
  expect(home.closest("[hidden]")).toBeNull();
  expect(home.dataset.active).toBe("false");
  expect(viewport.hasAttribute("inert")).toBe(true);
  expect(screen.getByRole("button", { name: "Policies" }).getAttribute("aria-current")).toBe("page");
  if (reverse) view.rerender(shell("home"));
  await act(async () => { finish(); await moduleReady; });
  expect(viewport.hasAttribute("inert")).toBe(false);
  expect(screen.queryByText("Loading workspace")).toBeNull();
  expect(home).toBe(screen.getByTestId("home"));
  expect(home.dataset.active).toBe(String(reverse));
  expect(!!screen.queryByTestId("policy")).toBe(!reverse);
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
  const gateway = screen.getByRole("button", { name: "Cloud Gateway" });
  expect(document.activeElement).toBe(gateway);
  fireEvent.keyDown(gateway, { key: "ArrowDown" });
  const connections = screen.getByRole("button", { name: "Connections" });
  expect(document.activeElement).toBe(connections);
  fireEvent.keyDown(connections, { key: "ArrowDown" });
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Policies" }));
  fireEvent.keyDown(window, { ctrlKey: true, key: "3" });
  expect(jump).toHaveBeenCalledWith("routing");
  const dialog = document.createElement("div");
  dialog.setAttribute("aria-modal", "true");
  document.body.appendChild(dialog);
  try {
    fireEvent.keyDown(window, { ctrlKey: true, key: "1" });
    fireEvent.keyDown(window, { ctrlKey: true, key: "8" });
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

it("keeps a narrow workspace still during presses and preserves the desktop preference", () => {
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
  const content = screen.getByRole("button", { name: "Content" });
  fireEvent.pointerDown(content);
  content.focus();
  fireEvent.keyDown(content, { key: "Escape" });
  expect(expanded()).toBe("true");
  expect(document.activeElement).toBe(content);
  fireEvent.keyDown(menu, { key: "Escape", isComposing: true });
  expect(expanded()).toBe("true");
  const dialog = document.createElement("dialog");
  dialog.open = true;
  document.body.appendChild(dialog);
  try {
    fireEvent.keyDown(menu, { key: "Escape" });
    expect(expanded()).toBe("true");
  } finally {
    dialog.remove();
  }
  fireEvent.click(screen.getByRole("button", { name: "About" }));
  expect(navigate).toHaveBeenCalledWith("about");
  expect(expanded()).toBe("false");
  vi.stubGlobal("innerWidth", 960);
  fireEvent.resize(window);
  expect(expanded()).toBe("true");
  expect(localStorage.getItem("hypomux.sidebar")).toBe("expanded");
});
