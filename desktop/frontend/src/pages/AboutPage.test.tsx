// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AboutPage } from "./AboutPage";
import { productInfo } from "../product";
import { PageActivity } from "../components/shell/PageActivity";
import messages from "../i18n/legacy.messages.json";

const mocks = vi.hoisted(() => ({ check: vi.fn(), download: vi.fn(), redownload: vi.fn(), installAndQuit: vi.fn(), progress: vi.fn(), openURL: vi.fn(), notify: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: { updater: {
  check: mocks.check, download: mocks.download, redownload: mocks.redownload, installAndQuit: mocks.installAndQuit, progress: mocks.progress,
} } }));
vi.mock("../platform/desktop", () => ({ desktopPlatform: { openURL: mocks.openURL } }));
vi.mock("../components/notifications/AppNotifications", () => ({
  useAppNotifications: () => ({ notify: mocks.notify }),
}));
const language = vi.hoisted(() => ({ locale: "en" as "en" | "zh" }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({
  locale: language.locale,
  t: (key: string) => key === "about_notice_text" ? messages[language.locale].about_notice_text : key,
}) }));

beforeEach(() => {
  mocks.progress.mockResolvedValue({ state: "idle", downloaded: 0, total: 0 });
  // Give Tabster a visible viewport; jsdom otherwise hides every focus target.
  vi.spyOn(document.body, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 1280, 800));
  vi.spyOn(HTMLElement.prototype, "offsetParent", "get").mockImplementation(function (this: HTMLElement) {
    if (!this.isConnected || this === document.body || getComputedStyle(this).position === "fixed") return null;
    for (let element: HTMLElement | null = this; element; element = element.parentElement) {
      if (element.hidden || getComputedStyle(element).display === "none") return null;
    }
    return this.parentElement;
  });
  // Model browser scrolling when a dialog focuses a link at the end of long notes.
  const focus = HTMLElement.prototype.focus;
  vi.spyOn(HTMLElement.prototype, "focus").mockImplementation(function (this: HTMLElement, options?: FocusOptions) {
    focus.call(this, options);
    const notes = this.closest<HTMLElement>(".update-notes");
    if (notes && !options?.preventScroll) notes.scrollTop = 900;
  });
});

it("resolves an agent credential on each retry and only redownloads on request", async () => {
  mocks.check.mockResolvedValue({ available: true, current_version: "2.7.0", release: {
    tag_name: "v2.7.1", installer_digest: "sha256:one", installer_size: 100, notes: "New release",
  } });
  mocks.download.mockResolvedValueOnce("expired-id").mockResolvedValue("current-id");
  mocks.redownload.mockResolvedValue("fresh-id");
  mocks.installAndQuit.mockRejectedValue(new Error("Could not start installer"));
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const dialog = await screen.findByRole("dialog");
  for (let attempt = 1; attempt <= 2; attempt++) {
    fireEvent.click(within(dialog).getByRole("button", { name: "about_update_now" }));
    await waitFor(() => {
      expect(mocks.installAndQuit).toHaveBeenCalledTimes(attempt);
      expect(within(dialog).getByRole("button", { name: "about_update_now" }).hasAttribute("disabled")).toBe(false);
    });
    expect(mocks.download).toHaveBeenCalledTimes(attempt);
    expect(mocks.installAndQuit).toHaveBeenLastCalledWith(attempt === 1 ? "expired-id" : "current-id");
    expect(mocks.redownload).not.toHaveBeenCalled();
  }
  expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Update incomplete", intent: "error" }));
  fireEvent.click(within(dialog).getByRole("button", { name: "Download again" }));
  await waitFor(() => {
    expect(mocks.installAndQuit).toHaveBeenCalledTimes(3);
    expect(within(dialog).getByRole("button", { name: "about_update_now" }).hasAttribute("disabled")).toBe(false);
  });
  expect(mocks.download).toHaveBeenCalledTimes(2);
  expect(mocks.redownload).toHaveBeenCalledOnce();
  expect(mocks.installAndQuit).toHaveBeenLastCalledWith("fresh-id");

  // A later check must not install a cached package belonging to another release.
  fireEvent.click(within(dialog).getByRole("button", { name: "about_update_later" }));
  const checkButton = await screen.findByRole("button", { name: "about_check_update" });
  const nextRelease = { tag_name: "v2.7.2", installer_digest: "sha256:two", installer_size: 120 };
  mocks.check.mockResolvedValue({ available: true, current_version: "2.7.0", release: nextRelease });
  fireEvent.click(checkButton);
  const nextDialog = await screen.findByRole("dialog");
  expect(within(nextDialog).queryByRole("button", { name: "Download again" })).toBeNull();
  fireEvent.click(within(nextDialog).getByRole("button", { name: "about_update_now" }));
  await waitFor(() => expect(mocks.installAndQuit).toHaveBeenCalledTimes(4));
  expect(mocks.download).toHaveBeenCalledTimes(3);
  expect(mocks.download).toHaveBeenLastCalledWith(nextRelease);
});

it("does not install a finished download after the requesting view closed", async () => {
  mocks.check.mockResolvedValue({ available: true, current_version: "2.7.0", release: { tag_name: "v2.7.1" } });
  let finish!: (value: string) => void;
  mocks.download.mockImplementationOnce(() => new Promise<string>(resolve => { finish = resolve; }));
  const view = render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const button = await screen.findByRole("button", { name: "about_update_now" });
  fireEvent.click(button);
  fireEvent.click(button);
  expect(mocks.download).toHaveBeenCalledOnce();
  view.unmount();
  finish("late-id");
  await new Promise(resolve => setTimeout(resolve, 0));
  expect(mocks.installAndQuit).not.toHaveBeenCalled();
});

it.each([0, 400])("preserves the log while downloading and retrying with a total of %d bytes", async total => {
  const release = { tag_name: "v3.1.0", installer_size: total, notes: "### Reference\n\n" + "A long list of changes.\n\n".repeat(35) };
  mocks.check.mockResolvedValueOnce({ available: true, current_version: productInfo.version, release });
  mocks.progress.mockResolvedValue({ state: "downloading", downloaded: 100, total, message: "GitHub" });
  let interrupt!: (reason: Error) => void;
  mocks.download.mockImplementationOnce(() => new Promise<string>((_, reject) => { interrupt = reject; }))
    .mockResolvedValueOnce("retry-id");
  mocks.installAndQuit.mockResolvedValueOnce(undefined);
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const dialog = within(await screen.findByRole("dialog"));
  const notes = dialog.getByRole("region");
  const heading = dialog.getByText("Reference");
  notes.scrollTop = 310;
  fireEvent.click(dialog.getByRole("button", { name: "about_update_now" }));
  await dialog.findByText("GitHub");
  const progress = dialog.getByRole("progressbar", { name: "Download progress" });
  expect(progress.getAttribute("aria-valuenow")).toBe(total ? "25" : null);
  expect(dialog.queryByRole("button", { name: "Close" })).toBeNull();
  expect(dialog.getByText("Reference")).toBe(heading);
  expect(notes.scrollTop).toBe(310);

  interrupt(new Error("Download interrupted"));
  expect((await dialog.findByRole("alert")).textContent).toContain("Download interrupted");
  expect(dialog.queryByRole("progressbar")).toBeNull();
  expect(mocks.installAndQuit).not.toHaveBeenCalled();
  fireEvent.click(dialog.getByRole("button", { name: "about_update_now" }));
  await waitFor(() => expect(mocks.installAndQuit).toHaveBeenCalledWith("retry-id"));
  expect(mocks.download).toHaveBeenCalledTimes(2);
  expect(mocks.redownload).not.toHaveBeenCalled();
  expect(dialog.getByText("Reference")).toBe(heading);
  expect(dialog.getByRole("region").scrollTop).toBe(310);
  expect(dialog.queryByRole("alert")).toBeNull();
});

it("shows verification and launch separately and ignores late download progress", async () => {
  mocks.check.mockResolvedValue({ available: true, current_version: "2.7.0", release: {
    tag_name: "v2.7.1", installer_digest: "sha256:one", installer_size: 100,
  } });
  let finishDownload!: (id: string) => void;
  mocks.download.mockImplementation(() => new Promise<string>((resolve) => { finishDownload = resolve; }));
  let finishInstall!: () => void;
  mocks.installAndQuit.mockImplementation(() => new Promise<void>((resolve) => { finishInstall = resolve; }));
  let lateProgress!: (value: object) => void;
  mocks.progress.mockResolvedValueOnce({ state: "verifying", downloaded: 100, total: 100 })
    .mockImplementationOnce(() => new Promise((resolve) => { lateProgress = resolve; }));
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "about_update_now" }));
  await within(dialog).findByRole("button", { name: "Verifying installer…" });
  await waitFor(() => expect(lateProgress).toBeTypeOf("function"));
  finishDownload("installer-id");
  await within(dialog).findByRole("button", { name: "Starting installer…" });
  lateProgress({ state: "downloading", downloaded: 20, total: 100 });
  finishInstall();
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Download complete" })));
  expect(within(dialog).getByRole("button", { name: "Starting installer…" })).toBeTruthy();
});

afterEach(() => {
  cleanup();
  language.locale = "en";
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

it.each([true, false])("opens and reopens notes at the top (footer link: %s)", async (hasLink) => {
  mocks.check.mockResolvedValue({
    available: true,
    current_version: "2.5.8",
    release: {
      tag_name: "v2.5.9",
      notes: "# What's new\n\n" + "Update details.\n\n".repeat(60) +
        (hasLink ? "[Full changelog](https://github.com/Hypostasis-Cat/HypoMux/releases)" : "End of notes."),
    },
  });
  render(<AboutPage />);

  for (let attempt = 0; attempt < 3; attempt++) {
    // Dialog removal and Tabster releasing aria-hidden on the page are separate
    // events. Wait for the real accessible, enabled trigger before reopening.
    const checkButton = await waitFor(() => {
      const button = screen.getByRole("button", { name: "about_check_update" });
      expect(button.hasAttribute("disabled")).toBe(false);
      return button;
    });
    fireEvent.click(checkButton);
    const dialog = await screen.findByRole("dialog");
    const title = within(dialog).getByText("about_update_available_title");
    const notes = dialog.querySelector<HTMLElement>(".update-notes")!;
    await waitFor(() => {
      expect(document.activeElement).toBe(title);
      expect(notes.scrollTop).toBe(0);
      expect(notes.parentElement!.scrollTop).toBe(0);
    });
    // Reading is not interrupted by a continuous scroll reset.
    notes.scrollTop = 400;
    fireEvent.scroll(notes);
    expect(notes.scrollTop).toBe(400);
    if (hasLink) {
      fireEvent.click(within(dialog).getByRole("link", { name: "Full changelog" }));
      expect(mocks.openURL).toHaveBeenCalledWith("https://github.com/Hypostasis-Cat/HypoMux/releases");
    }
    fireEvent.click(within(dialog).getByRole("button", { name: "about_update_later" }));
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(screen.getByRole("button", { name: "about_check_update" })).toBe(checkButton);
    });
  }
});

it.each(["zh", "en"] as const)("reads the complete %s log offline without checking for updates", async locale => {
  language.locale = locale;
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: locale === "en" ? "Release notes" : "更新日志" }));
  const dialog = await screen.findByRole("dialog");
  const notes = within(dialog).getByRole("region");
  expect(notes.hasAttribute("data-copyable")).toBe(true);
  expect(dialog.textContent).toContain("v" + productInfo.version);
  const original = __CURRENT_RELEASE_NOTES__[locale];
  expect(original.length).toBeGreaterThan(0);
  for (const heading of original.matchAll(/^### (.+)$/gm)) {
    expect(notes.textContent).toContain(heading[1].trim());
  }
  const lastLink = [...original.matchAll(/\[([^\]]+)\]\(https?:\/\/[^)]+\)/g)].at(-1);
  if (lastLink) expect(within(notes).getByRole("link", { name: lastLink[1] })).toBeTruthy();
  expect(mocks.check).not.toHaveBeenCalled();
  expect(mocks.download).not.toHaveBeenCalled();
});

it("offers a retry without mixing an older stable log with a newer installed version", async () => {
  const release = { tag_name: "v2.5.0", notes: "Stable archive only" };
  mocks.check.mockRejectedValueOnce(new Error("Network unavailable")).mockResolvedValueOnce({
    available: false, current_version: productInfo.version, release,
  });
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByText("Network unavailable").hasAttribute("data-copyable")).toBe(true);
  fireEvent.click(within(dialog).getByRole("button", { name: "Try again" }));
  await within(dialog).findByText("You're up to date");
  expect(dialog.textContent).not.toContain(release.notes);
  expect(within(dialog).getByRole("region").textContent!.length).toBeGreaterThan(0);
  expect(within(dialog).queryByRole("button", { name: "about_update_now" })).toBeNull();
});

it("keeps a dismissed dialog closed if a retry completes later", async () => {
  let finish!: (result: object) => void;
  mocks.check.mockRejectedValueOnce(new Error("Timed out"))
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const dialog = within(await screen.findByRole("dialog"));
  fireEvent.click(dialog.getByRole("button", { name: "Try again" }));
  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  finish({ available: true, current_version: productInfo.version, release: { tag_name: "v3.0.0" } });
  await new Promise(resolve => setTimeout(resolve, 0));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByRole("button", { name: "about_check_update" }).hasAttribute("disabled")).toBe(false);
});

it("shows a link to the correct release instead of borrowing old notes for an empty offer", async () => {
  const release = { tag_name: "v3.1.0", notes: "  ", page_url: "https://example.com/v3.1.0" };
  mocks.check.mockResolvedValueOnce({ available: true, current_version: productInfo.version, release });
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const notes = await screen.findByRole("region", { name: "about_update_notes_label" });
  expect(notes.textContent).toContain("about_update_notes_empty");
  fireEvent.click(within(notes).getByRole("link"));
  expect(mocks.openURL).toHaveBeenCalledWith(release.page_url);
});

it("renders lists, code and tables without loading images or running HTML", async () => {
  const notes = "### Details\n\n> Heads up\n\n- A `code` sample\n\n| A | B |\n|---|---|\n| x | y |\n\n![alt](https://example.com/a.png)\n\n<script>leak()</script>";
  mocks.check.mockResolvedValueOnce({ available: true, current_version: "1.0.0", release: { notes, tag_name: "v2.0.0" } });
  render(<AboutPage />);
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  const body = await screen.findByRole("region", { name: "about_update_notes_label" });
  for (const tag of ["h3", "blockquote", "li", "code", "table"]) expect(body.querySelector(tag)).toBeTruthy();
  expect(body.querySelector("img, script")).toBeNull();
  expect(body.textContent).toContain("alt");
  expect(mocks.openURL).not.toHaveBeenCalled();
});

it("ignores a late check after switching to a different workspace", async () => {
  let finish!: (value: object) => void;
  mocks.check.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const renderPage = (active: boolean) => <PageActivity.Provider value={active}><AboutPage /></PageActivity.Provider>;
  const view = render(renderPage(true));
  fireEvent.click(screen.getByRole("button", { name: "about_check_update" }));
  view.rerender(renderPage(false));
  finish({ available: true, current_version: "1", release: { tag_name: "v2" } });
  await screen.findByRole("button", { name: "about_check_update" });
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("renders non-http release-note links as inert text", async () => {
  mocks.check.mockResolvedValue({
    available: true,
    current_version: "2.8.2",
    release: {
      tag_name: "v2.8.3",
      notes: "[docs](file:///C:/Windows/System32) and [evil](javascript:alert(1)) stay inert; [ok](https://example.com) opens.",
    },
  });
  render(<AboutPage />);
  const checkButton = await waitFor(() => {
    const button = screen.getByRole("button", { name: "about_check_update" });
    expect(button.hasAttribute("disabled")).toBe(false);
    return button;
  });
  fireEvent.click(checkButton);
  const dialog = await screen.findByRole("dialog");
  // Only the https link is interactive; other schemes never reach the shell.
  const links = within(dialog).getAllByRole("link");
  expect(links).toHaveLength(1);
  fireEvent.click(links[0]);
  expect(mocks.openURL).toHaveBeenCalledTimes(1);
  expect(mocks.openURL).toHaveBeenCalledWith("https://example.com");
});

it.each([
  ["zh", "前往官网赞助", "https://hypomux.com/sponsor/"],
  ["en", "Sponsor HypoMux", "https://hypomux.com/en/sponsor/"],
] as const)("retains the full %s notice and one website sponsorship link with no payment images", (locale, name, href) => {
  language.locale = locale;
  const { container } = render(<AboutPage />);
  expect(container.querySelector(".about-notice p")?.textContent).toBe(messages[locale].about_notice_text);
  expect(container.querySelectorAll('a[href*="/sponsor/"]')).toHaveLength(1);
  expect(container.querySelector(".project-website")?.getAttribute("href")).toBe(
    locale === "en" ? "https://hypomux.com/en/" : "https://hypomux.com/",
  );
  const sponsor = screen.getByRole("link", { name });
  expect(sponsor.getAttribute("href")).toBe(href);
  expect(sponsor.getAttribute("rel")).toContain("noopener");
  expect(Array.from(container.querySelectorAll("img"), img => img.getAttribute("src"))).toEqual([
    "/brand.svg", "/support/SignPath/SignPath.png",
  ]);
  fireEvent.click(sponsor);
  expect(mocks.openURL).toHaveBeenCalledOnce();
  expect(mocks.openURL).toHaveBeenCalledWith(href);
});
