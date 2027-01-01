import { describe, expect, it } from "vitest";
import { prepareNotificationMessage } from "./notificationMessage";

describe("prepareNotificationMessage", () => {
  it.each([
    ["未获得管理员权限，聚合未启动", "Approve the Windows permission prompt"],
    ["SOCKS5 与 HTTP 端口不能相同（socks_port=100，http_port=100）", "different ports"],
    ["SOCKS5 端口必须在 1–65534 之间", "1 to 65534"],
    ["第 1 个 DoT 地址无效：端口必须在 1–65535 之间", "1 to 65535"],
    ["网络体检已在运行", "already running"],
    ["请输入有效 IP 或 CIDR", "valid IP address"],
    ["配置错误：DNS 出口网卡标识无效", "adapter for DNS"],
    ["当前 Core 不支持 DNS 优先级，请更新核心后重试", "DNS priority settings"],
    ["网络设置尚未恢复，请重试恢复网络。", "Retry cleanup"],
  ])("explains %s and preserves the original diagnostic", (raw, action) => {
    const result = prepareNotificationMessage(raw, "error", "en");
    expect(result.summary).toContain(action);
    expect(result.detail).toBe(raw);
  });

  it("explains compatibility notices in English without hiding their original text", () => {
    const message = "提示：TUN IPv6 地址配置失败，当前仅接管 IPv4 流量。";
    expect(prepareNotificationMessage(message, "info", "en")).toEqual({
      summary: "TUN could not configure IPv6. Only IPv4 traffic is using the tunnel.",
      detail: message,
    });
    expect(prepareNotificationMessage(message, "info", "zh").summary).toBe(message);
  });

  it("keeps unfamiliar Chinese errors in Details instead of the English summary", () => {
    const result = prepareNotificationMessage("未识别的错误", "error", "en");
    expect(result.summary).not.toMatch(/\p{Script=Han}/u);
    expect(result.detail).toBe("未识别的错误");
  });

  it("keeps transport details out of the primary error message", () => {
    const raw = "stage=tun_data_path endpoint=http://www.msftconnecttest.com/connecttest.txt: curl (28) Resolving timed out after 4007 milliseconds";
    expect(prepareNotificationMessage(raw, "error", "zh")).toEqual({
      summary: "操作超时，请稍后重试。",
      detail: raw,
    });
  });

  it("keeps short success messages directly visible", () => {
    expect(prepareNotificationMessage("设置已保存", "success", "zh")).toEqual({
      summary: "设置已保存",
      detail: undefined,
    });
  });

  it("folds long informational text into details", () => {
    const raw = "a".repeat(140);
    const result = prepareNotificationMessage(raw, "info", "en");
    expect(result.summary).toHaveLength(70);
    expect(result.detail).toBe(raw);
  });
});
