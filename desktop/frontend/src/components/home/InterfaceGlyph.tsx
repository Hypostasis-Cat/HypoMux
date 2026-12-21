import { Cloud, EthernetPort, RadioTower, Smartphone, Wifi } from "lucide-react";
import type { AdapterView } from "../../platform/contracts";

export type Interface = Pick<AdapterView, "kind" | "is_virtual"> & Partial<Pick<AdapterView, "name" | "id" | "description">>;

export function interfaceKind(adapter: Interface) {
  if (adapter.is_virtual) return "virtual";
  if (adapter.kind === "wifi") return "wifi";
  if (/usb (?:tether|共享)|rndis|remote ndis|iphone/i.test([adapter.name, adapter.description].join(" "))) return "usb";
  if (/^(?:cellular|wwan|mobile)$/i.test(adapter.kind)) return "mobile";
  return "ethernet";
}

export function InterfaceGlyph({ adapter }: { adapter: Interface }) {
  const Icon = { virtual: Cloud, wifi: Wifi, usb: Smartphone, mobile: RadioTower, ethernet: EthernetPort }[interfaceKind(adapter)];
  return <Icon aria-hidden="true" size={22} strokeWidth={1.9} />;
}
