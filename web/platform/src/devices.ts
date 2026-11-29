type Item = Record<string, any>;
export interface Device {
  id: string;
  name: string;
  model: string;
  channels: Item[];
}
export type DeviceSection = "live" | "recordings" | "controls" | "settings";
export interface DeviceRoute {
  deviceId: string;
  section: DeviceSection;
  channelId: string;
}

export function deviceHealthSummary(channels: Item[], health: Item[]) {
  const states = channels.map((c) => health.find((h) => h.id === c.id)?.state || "unknown");
  const recording = states.filter((state) => state === "recording").length;
  const hasIssue = states.some((state) =>
    ["unavailable", "storage_unavailable", "stalled", "auth_required"].includes(state),
  );
  const label = hasIssue ? "需关注"
    : recording ? `${recording}/${channels.length} 路录像`
    : states.includes("receiving") ? "正在接收画面"
    : states.length && states.every((state) => state === "idle") ? "录像暂停"
    : "等待检测";
  return { recording, hasIssue, label, tone: hasIssue ? "amber" : recording ? "green" : "neutral" };
}

export function groupDevices(channels: Item[]): Device[] {
  const devices = new Map<string, Device>();
  for (const c of channels) {
    const id = c.device_id || c.id;
    if (!id || !c.id) continue;
    if (!devices.has(id))
      devices.set(id, {
        id,
        name: String(c.name || id).replace(/ · 镜头 \d+$/, ""),
        model: c.model || "",
        channels: [],
      });
    devices.get(id)!.channels.push(c);
  }
  for (const device of devices.values())
    device.channels.sort((a, b) => (a.lens || 0) - (b.lens || 0));
  return [...devices.values()];
}

export function deviceHash(
  deviceId: string,
  section: DeviceSection = "live",
  channelId = "",
) {
  return (
    `#/devices/${encodeURIComponent(deviceId)}/${section}` +
    (channelId ? "?" + new URLSearchParams({ channel: channelId }) : "")
  );
}

export function parseDeviceRoute(
  hash: string,
  role: string,
): DeviceRoute | null {
  const [path, query = ""] = hash.slice(1).split("?");
  const match =
    /^\/devices\/([^/]+)\/(live|recordings|controls|settings)\/?$/.exec(path);
  if (!match) return null;
  try {
    const deviceId = decodeURIComponent(match[1]);
    if (!deviceId.trim()) return null;
    const section = match[2] as DeviceSection;
    const allowed =
      section === "live" ||
      (section === "recordings"
        ? role === "admin" || role === "member"
        : role === "admin");
    return {
      deviceId,
      section: allowed ? section : "live",
      channelId: new URLSearchParams(query).get("channel") || "",
    };
  } catch {
    return null;
  }
}

export function selectDeviceChannel(
  device: Device | undefined,
  preferred: string,
  previous = "",
): string {
  if (!device) return "";
  return (
    device.channels.find((c) => c.id === preferred)?.id ||
    device.channels.find((c) => c.id === previous)?.id ||
    device.channels[0]?.id ||
    ""
  );
}
