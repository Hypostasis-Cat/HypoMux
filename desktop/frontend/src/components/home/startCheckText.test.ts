import { expect, it } from "vitest";
import { startCheckText } from "./startCheckText";

const risk = { code: "foreign_tun", title: "第三方隧道", detail: "检测到 Example VPN", level: "warning" };

it("keeps the original check and identifies the conflicting tunnel in English", () => {
  const translated = startCheckText(risk, "en", "Example VPN");
  expect(translated.title).toContain("Example VPN");
  expect(translated.detail).toContain("stop HypoMux");
  expect(translated.original).toContain(risk.detail);
  expect(startCheckText(risk, "zh")).toEqual({ title: risk.title, detail: risk.detail });
});

it("preserves an unknown blocker and already translated evidence", () => {
  const unknown = startCheckText({ ...risk, level: "blocker", code: "unknown" }, "en");
  expect(unknown.title).toBe("Startup blocked");
  expect(unknown.original).toContain(risk.detail);
  const evidence = { title: "Network check", detail: "Check your gateway." };
  expect(startCheckText({ ...risk, ...evidence }, "en")).toEqual(evidence);
});
