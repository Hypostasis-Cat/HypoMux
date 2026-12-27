// @vitest-environment jsdom
import { expect, it, vi } from "vitest";
import { appServices } from "../platform/services";
import { installDesignPreview } from "./design";

vi.mock("../platform/services", () => ({ appServices: { routing: {} } }));
vi.mock("../platform/desktop", () => ({ desktopPlatform: {} }));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: () => false }));
vi.mock("../pages/preferences/usePreferences", () => ({ emptySettings: {} }));

const preview = async (mode: string) => {
  window.history.replaceState(null, "", "/?fixture=design&page=routing&multipath=" + mode);
  installDesignPreview();
  return appServices.routing.snapshot();
};

it("offers an opt-in shared exit for explicit process, domain and exact IP bindings", async () => {
  expect((await preview("0")).outbounds?.some(item => item.id.startsWith("remote_"))).toBe(false);
  const { revision } = await preview("1");
  const binding = { outbound: "remote_ab", remote_target: "1.1.1.1:443" };
  const rules = [
    { ...binding, match_type: "process", value: "browser.exe" },
    { ...binding, match_type: "domain", value: "lab.example" },
    { ...binding, match_type: "ip", value: "1.1.1.1" },
  ];
  for (const rule of rules) {
    expect((await appServices.routing.validate(rule, rules.filter(item => item !== rule))).valid).toBe(true);
    expect((await appServices.routing.validate({ ...rule, remote_target: "1.1.1.1:8443" }, [])).valid).toBe(false);
    expect((await appServices.routing.validate({ ...rule, remote_target: undefined }, [])).valid).toBe(rule.match_type === "ip");
  }
  expect((await appServices.routing.validate({ ...rules[2], value: "1.1.1.0/24" }, [])).valid).toBe(false);
  expect(await appServices.routing.save(rules, undefined, revision)).toMatchObject({ rules, restart_reason: "remote_exit" });
});

it("blocks a changed pairing until explicitly rebound or disabled", async () => {
  const { rules, revision } = await preview("changed");
  const stale = rules!.find(item => item.remote_target === "1.1.1.1:8443")!;
  expect((await appServices.routing.validate(stale, [])).valid).toBe(false);
  await expect(appServices.routing.save([stale], undefined, revision)).rejects.toThrow();
  const disabled = { ...stale, disabled: true };
  expect(await appServices.routing.save([disabled], undefined, revision)).toMatchObject({ rules: [disabled] });
});
