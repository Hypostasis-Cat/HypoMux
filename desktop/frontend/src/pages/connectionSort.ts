import type { ConnectionView } from "../platform/services";

export type ConnectionSortKey = "process" | "destination" | "policy" | "traffic" | "duration";

export type ConnectionSort = {
  key: ConnectionSortKey;
  direction: "ascending" | "descending";
};

const compareLabels = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" }).compare;

export const sortByConnection = <T>(
  items: readonly T[],
  sort: ConnectionSort,
  connectionOf: (item: T) => ConnectionView,
): T[] => {
  const direction = sort.direction === "ascending" ? 1 : -1;

  const value = (connection: ConnectionView): string | number => {
    switch (sort.key) {
      case "process":
        return connection.process || connection.domain || connection.remote_ip || connection.target || "";
      case "destination":
        return connection.domain || connection.remote_ip || connection.target || "";
      case "policy":
        return [connection.outbound, connection.outbound_detail, connection.proxy_name, connection.adapter].filter(Boolean).join(" ");
      case "traffic":
        return connection.bytes_up + connection.bytes_down;
      case "duration": {
        const startedAt = Date.parse(connection.started_at);
        return Number.isFinite(startedAt) ? -startedAt : Number.MAX_SAFE_INTEGER;
      }
    }
  };

  // Parse timestamps and assemble policy labels once per row on each snapshot.
  const keyed = items.map(item => ({ item, key: value(connectionOf(item)) }));
  keyed.sort(({ key: left }, { key: right }) => direction * (
    typeof left === "number" && typeof right === "number"
      ? left - right
      : compareLabels(String(left), String(right))
  ));
  return keyed.map(({ item }) => item);
};

export const sortConnections = (
  connections: readonly ConnectionView[],
  sort: ConnectionSort | null,
): readonly ConnectionView[] => sort ? sortByConnection(connections, sort, item => item) : connections;
