// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { appServices, type AdapterView } from "../../platform/services";
import { LocalTransfer } from "./LocalTransfer";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({locale: "en"}) }));
vi.mock("../../platform/services", () => ({
  appServices: {transfers: {
    status: vi.fn(async () => ({state: ""})),
    start: vi.fn(async () => ({state: "done", downloaded: 0, total: 0})),
    action: vi.fn(),
  }},
}));

afterEach(() => { cleanup(); vi.resetAllMocks(); });

const url = "https://example.test/file.bin";
const probeLabel = /Allow a second link/;
async function openTransfer() {
  const adapters = ["LAN", "Wi-Fi"].map(id => ({id, name: id, operational: true, selected: true})) as AdapterView[];
  render(<LocalTransfer adapters={adapters} locked={false} engineRunning={false} preview={false} />);
  fireEvent.click(screen.getByRole("button", {name: "Compare links and download a file"}));
  const input = await screen.findByRole("textbox");
  fireEvent.change(input, {target: {value: url}});
  fireEvent.click(screen.getByRole("checkbox", {name: "LAN"}));
  expect(screen.queryByRole("checkbox", {name: probeLabel})).toBeNull();
  fireEvent.click(screen.getByRole("checkbox", {name: "Wi-Fi"}));
  return {input, probe: screen.getByRole("checkbox", {name: probeLabel}) as HTMLInputElement};
}

it("requires fresh permission after editing the file link or adapter selection", async () => {
  const {input, probe} = await openTransfer();
  expect(probe.checked).toBe(false);
  fireEvent.click(probe);
  expect(probe.checked).toBe(true);
  fireEvent.change(input, {target: {value: url + "?other"}});
  expect(probe.checked).toBe(false);
  fireEvent.click(probe);
  fireEvent.click(screen.getByRole("checkbox", {name: "Wi-Fi"}));
  fireEvent.click(screen.getByRole("checkbox", {name: "Wi-Fi"}));
  expect((screen.getByRole("checkbox", {name: probeLabel}) as HTMLInputElement).checked).toBe(false);
});

it("sends the probe option only for the requested download", async () => {
  const {input, probe} = await openTransfer();
  fireEvent.click(probe);
  fireEvent.click(screen.getByRole("button", {name: "Download file"}));
  await waitFor(() => expect(appServices.transfers.start).toHaveBeenCalledWith(url, ["LAN", "Wi-Fi"], false, true));
  await waitFor(() => expect((input as HTMLInputElement).value).toBe(""));
  expect(probe.checked).toBe(false);
});

it("never adds the extra probe to a link comparison", async () => {
  const {probe} = await openTransfer();
  fireEvent.click(probe);
  fireEvent.click(screen.getByRole("button", {name: "Compare links"}));
  await waitFor(() => expect(appServices.transfers.start).toHaveBeenCalledWith(url, ["LAN", "Wi-Fi"], true, false));
});

it("recovers from a missed status poll without restarting the download or losing its controls", async () => {
  await openTransfer();
  const job = {state: "running", downloaded: 0, total: 1048576, compare: false, single: false};
  vi.mocked(appServices.transfers.start).mockResolvedValueOnce(job);
  vi.mocked(appServices.transfers.status)
    .mockRejectedValueOnce(new Error("temporary interruption"))
    .mockResolvedValue({...job, state: "done", downloaded: job.total, file: "result.bin"});
  fireEvent.click(screen.getByRole("button", {name: "Download file"}));
  expect(await screen.findByText(/temporary interruption/)).toBeTruthy();
  expect(screen.getByRole("button", {name: "Cancel task"})).toBeTruthy();
  expect(await screen.findByText("result.bin", {}, {timeout: 3500})).toBeTruthy();
  expect(screen.queryByText(/temporary interruption/)).toBeNull();
  expect(screen.queryByRole("button", {name: "Cancel task"})).toBeNull();
  expect(appServices.transfers.start).toHaveBeenCalledTimes(1);
});

it("keeps a rejected start visible after the idle status refresh", async () => {
  await openTransfer();
  vi.mocked(appServices.transfers.start).mockRejectedValueOnce(new Error("invalid file link"));
  vi.mocked(appServices.transfers.status).mockClear();
  fireEvent.click(screen.getByRole("button", {name: "Download file"}));
  await waitFor(() => expect(appServices.transfers.status).toHaveBeenCalled());
  expect(screen.getByText(/invalid file link/)).toBeTruthy();
});

it("keeps a running file visible when a pause is rejected and shows its eventual completion", async () => {
  await openTransfer();
  const job = {state: "running", downloaded: 0, total: 1048576, compare: false, single: false};
  vi.mocked(appServices.transfers.start).mockResolvedValueOnce(job);
  vi.mocked(appServices.transfers.status).mockResolvedValue(job);
  fireEvent.click(screen.getByRole("button", {name: "Download file"}));
  const pause = await screen.findByRole("button", {name: "Pause chunks"});
  vi.mocked(appServices.transfers.action).mockRejectedValueOnce(new Error("cannot pause a single stream"));
  vi.mocked(appServices.transfers.status)
    .mockResolvedValueOnce({...job, single: true})
    .mockResolvedValue({...job, single: true, state: "done", downloaded: job.total, file: "complete.bin"});
  fireEvent.click(pause);
  await screen.findByText(/cannot pause/);
  await waitFor(() => expect(screen.queryByRole("button", {name: "Pause chunks"})).toBeNull());
  expect(screen.getByRole("progressbar", {name: "Transfer progress"})).toBeTruthy();
  await screen.findByText("complete.bin", {}, {timeout: 2500});
  expect(screen.queryByText(/cannot pause/)).toBeNull();
  expect(appServices.transfers.action).toHaveBeenCalledTimes(1);
  expect(appServices.transfers.start).toHaveBeenCalledTimes(1);
});

it("uses a shared speed scale and withholds the gain when the comparison is unstable", async () => {
  const result = {
    state: "done", compare: true, single: false, total: 48, downloaded: 48,
    results: [
      {name: "LAN", bps: 1048576, aggregate: false},
      {name: "", bps: 2097152, aggregate: true},
    ],
  };
  await openTransfer();
  expect(screen.getByText(/48 MiB plus overhead/)).toBeTruthy();
  vi.mocked(appServices.transfers.start).mockResolvedValueOnce(result);
  vi.mocked(appServices.transfers.status).mockResolvedValue(result);
  fireEvent.click(screen.getByRole("button", {name: "Compare links"}));
  expect(await screen.findByText("Too much variance to compare")).toBeTruthy();
  const meters = screen.getAllByRole("meter");
  expect(meters.map(m => m.getAttribute("aria-valuemax"))).toEqual(["2097152", "2097152"]);
  expect(screen.getByText("2.00 MiB/s")).toBeTruthy();
});

async function compareWithHint() {
  const {input, probe} = await openTransfer();
  fireEvent.click(probe);
  const result = {
    state: "done", compare: true, single: false, total: 48, downloaded: 48,
    comparison_id: "sample", fastest_id: "Wi-Fi", gain: -0.24,
  };
  vi.mocked(appServices.transfers.start).mockResolvedValueOnce({...result, state: "running"});
  vi.mocked(appServices.transfers.status).mockResolvedValue(result);
  fireEvent.click(screen.getByRole("button", {name: "Compare links"}));
  const single = await screen.findByRole("button", {name: "Download via Wi-Fi only"});
  return {input, single};
}

it("offers the comparison winner for this download without probing the other link", async () => {
  const {single} = await compareWithHint();
  fireEvent.click(single);
  await waitFor(() => expect(appServices.transfers.start).toHaveBeenLastCalledWith(url, ["Wi-Fi"], false, false));
  expect((screen.getByRole("checkbox", {name: "LAN"}) as HTMLInputElement).checked).toBe(true);
});

it("keeps the normal download on the original links even with a recommendation", async () => {
  await compareWithHint();
  fireEvent.click(screen.getByRole("button", {name: "Download file"}));
  await waitFor(() => expect(appServices.transfers.start).toHaveBeenLastCalledWith(url, ["LAN", "Wi-Fi"], false, true));
});

it("discards the shortcut when the URL or selection changes", async () => {
  const {input} = await compareWithHint();
  fireEvent.change(input, {target: {value: url + "?version=2"}});
  expect(screen.queryByRole("button", {name: "Download via Wi-Fi only"})).toBeNull();
  cleanup();
  await compareWithHint();
  const lan = screen.getByRole("checkbox", {name: "LAN"});
  fireEvent.click(lan);
  fireEvent.click(lan);
  expect(screen.queryByRole("button", {name: "Download via Wi-Fi only"})).toBeNull();
});
