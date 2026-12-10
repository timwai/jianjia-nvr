<script setup lang="ts">
import {
  computed,
  onMounted,
  onBeforeUnmount,
  reactive,
  ref,
  watch,
  nextTick,
} from "vue";
import Player from "./Player.vue";
import CameraControls from "./CameraControls.vue";
import DeviceHeader from "./DeviceHeader.vue";
import DeviceOperations from "./DeviceOperations.vue";
import {
  deviceHash,
  groupDevices,
  parseDeviceRoute,
  selectDeviceChannel,
  deviceHealthSummary,
  type DeviceSection,
} from "./devices";
import Accounts from "./Accounts.vue";
import ThemeButton from "./ThemeButton.vue";
import Icon from "./Icon.vue";
import ConfirmAction from "./ConfirmAction.vue";
import TaskHistory from "./TaskHistory.vue";
import CacheManager from "./CacheManager.vue";
import LibraryFiles from "./LibraryFiles.vue";
import { API, request, type LocalUser } from "./api";
import {
  canInstall,
  dismissInstallBanner,
  installApp,
  installDismissed,
  isIosSafari,
  isOnline,
  isStandalone,
  supportsOfflineShell,
  themeState,
  toggleTheme,
} from "./pwa";
const props = defineProps<{ user: LocalUser }>();
defineEmits<{ logout: [] }>();
const isAdmin = computed(() => props.user.role === "admin");
const roleLabel = computed(() =>
  props.user.role === "admin"
    ? "管理员"
    : props.user.role === "member"
      ? "成员"
      : "只读",
);

type Item = Record<string, any>;
const allTabs = [
  ["overview", "总览", "overview"],
  ["devices", "设备", "live"],
  ["live", "实时画面", "live"],
  ["libraries", "录像库", "libraries"],
  ["backups", "备份策略", "backups"],
  ["tasks", "任务记录", "archive"],
  ["accounts", "账号管理", "accounts"],
  ["settings", "设置", "settings"],
];
const tabs = computed(() =>
  isAdmin.value
    ? allTabs
    : allTabs.filter((t) => t[0] === "devices" || t[0] === "live"),
);
const validPages = computed(() =>
  isAdmin.value
    ? tabs.value.map((t) => t[0])
    : [...tabs.value.map((t) => t[0]), "me"],
);
const deviceRoute = ref(parseDeviceRoute(location.hash, props.user.role));
function routeFromHash() {
  if (deviceRoute.value) return "device";
  const name = location.hash.slice(1);
  if (name === "recordings") return "devices";
  return validPages.value.includes(name) ? name : tabs.value[0][0];
}
const page = ref(routeFromHash());
const lastStoragePage = ref("libraries");
const lastMePage = ref("settings");
watch(
  page,
  (val) => {
    if (["libraries", "backups", "tasks"].includes(val))
      lastStoragePage.value = val;
    if (["settings", "accounts"].includes(val)) lastMePage.value = val;
  },
  { immediate: true },
);
function syncRoute() {
  const previous = [
    page.value, deviceRoute.value?.deviceId, deviceRoute.value?.section,
  ].join(":");
  error.value = "";
  notice.value = "";
  deviceRoute.value = parseDeviceRoute(location.hash, props.user.role);
  page.value = routeFromHash();
  const current = [
    page.value, deviceRoute.value?.deviceId, deviceRoute.value?.section,
  ].join(":");
  if (previous !== current) nextTick(() => window.scrollTo({ top: 0 }));
  if (deviceRoute.value) {
    applyDeviceSelection();
    const canonical = deviceHash(
      deviceRoute.value.deviceId,
      deviceRoute.value.section,
      deviceRoute.value.channelId,
    );
    if (location.hash !== canonical) history.replaceState(null, "", canonical);
    return;
  }
  deviceSelectionKey = "";
  if (location.hash.slice(1) !== page.value)
    history.replaceState(null, "", "#" + page.value);
}
const titles: Item = {
  devices: ["我的设备", "按设备查看实时画面、历史录像和控制功能。"],
  overview: ["运行总览", "查看摄像头、录像和备份的实际状态。"],
  live: ["实时画面", "选择画面开始观看，可同时查看双镜头。"],
  recordings: ["录像回放", "时间轴合并所有录像库中的副本。"],
  libraries: ["录像库", "管理本地、挂载目录、SMB 共享、外置存储、对象存储与 WebDAV。"],
  backups: ["备份策略", "配置自动备份，保留录像副本、配置与时间轴索引。"],
  tasks: ["任务记录", "分类查看任务进展，停止任务或清理历史记录。"],
  settings: ["系统设置", "配置摄像头录像、告警静默与索引恢复。"],
  accounts: ["账号与访问", "管理小米接入授权和本机用户权限。"],
  me: ["我的", "查看本机账户、界面主题与应用安装状态。"],
};
const isStorageGroup = computed(
  () => isAdmin.value && ["libraries", "backups", "tasks"].includes(page.value),
);
const isMeGroup = computed(
  () =>
    (isAdmin.value && ["settings", "accounts"].includes(page.value)) ||
    page.value === "me",
);
const currentTabLabel = computed(() =>
  deviceRoute.value && activeDevice.value
    ? activeDevice.value.name
    : tabs.value.find((t) => t[0] === page.value)?.[1] ||
      titles[page.value]?.[0] ||
      "见家",
);
const data = ref<Item>({
  channels: [],
  libraries: [],
  policies: [],
  health: [],
  alerts: [],
  jobs: [],
  backup_policies: [],
  settings: {},
  notifications: [],
  bookmarks: [],
});
const devices = computed(() => groupDevices(data.value.channels));
const activeDevice = computed(() =>
  devices.value.find((d) => d.id === deviceRoute.value?.deviceId),
);
const viewChannels = computed(() =>
  page.value === "device"
    ? activeDevice.value?.channels || []
    : data.value.channels,
);
const contentPage = computed(() =>
  page.value === "device"
    ? activeDevice.value
      ? deviceRoute.value?.section
      : "unavailable"
    : page.value,
);
const isReplayPage = computed(
  () => page.value === "device" && contentPage.value === "recordings",
);
let deviceSelectionKey = "";
function applyDeviceSelection() {
  if (!deviceRoute.value) return;
  const next = selectDeviceChannel(
    activeDevice.value,
    deviceRoute.value.channelId,
  );
  if (
    next &&
    deviceRoute.value.channelId &&
    deviceRoute.value.channelId !== next
  ) {
    deviceRoute.value = { ...deviceRoute.value, channelId: next };
    history.replaceState(
      null,
      "",
      deviceHash(deviceRoute.value.deviceId, deviceRoute.value.section, next),
    );
  }
  const key = JSON.stringify([
    deviceRoute.value.deviceId,
    deviceRoute.value.section,
    next,
    deviceRoute.value.section === "live"
      ? activeDevice.value?.channels.map((c) => c.id)
      : undefined,
  ]);
  if (key === deviceSelectionKey) return;
  deviceSelectionKey = key;
  resetReplay();
  if (selectedChannel.value !== next) {
    selectedChannel.value = next;
  }
  if (deviceRoute.value.section === "live") {
    watching.value = activeDevice.value?.channels.map((c) => c.id) || [];
  }
}
function openDevice(
  deviceId: string,
  section: DeviceSection = "live",
  channelId = "",
) {
  location.hash = deviceHash(deviceId, section, channelId).slice(1);
  syncRoute();
  window.scrollTo({ top: 0 });
  error.value = "";
  notice.value = "";
}
function deviceChannel(id: string) {
  if (deviceRoute.value)
    openDevice(deviceRoute.value.deviceId, deviceRoute.value.section, id);
}
function backToDevices() {
  go("devices");
}
const loading = ref(true),
  connected = ref(false),
  error = ref(""),
  notice = ref(""),
  busy = ref("");
const settings = reactive<Item>({});
let settingsLoaded = false;
let selectionInitialized = false,
  segmentRequest = 0;
const alertOpen = ref(false),
  showRecovered = ref(false),
  watching = ref<string[]>([]);
const today = () => {
  const d = new Date();
  d.setMinutes(d.getMinutes() - d.getTimezoneOffset());
  return d.toISOString().slice(0, 10);
};
const selectedDay = ref(today()),
  selectedChannel = ref(""),
  selectedLibrary = ref(""),
  segments = ref<Item[]>([]),
  truncated = ref(false);
const activeSegment = ref<Item>(),
  replayJob = ref(""),
  replayURL = ref(""),
  replayStatus = ref(""),
  replayVideo = ref<HTMLVideoElement>();
const replayMode = ref<"native" | "compatible">("native");
const replayPending = ref(false);
const replayComplete = ref(false);
let replayOffset = 0,
  playerSequence = 0,
  replayFailed = false;
let hls: import("hls.js/light").default | undefined;
let replayRequest = 0,
  replayStarted = 0,
  prefetched = "";
const rangeStart = ref(""),
  rangeEnd = ref("");
const locateTime = ref(""),
  requestedSeek = ref(0),
  bookmarkTitle = ref("");
const fileLibrary = ref<Item>();
const modal = ref(""),
  form = reactive<Item>({});
const recovery = ref<Item>(),
  rollbackID = ref(""),
  fileInput = ref<HTMLInputElement>();
let timer: ReturnType<typeof setInterval>;
let replayTimer: ReturnType<typeof setTimeout>;
let refreshCount = 0;
let refreshing = false,
  disposed = false;
const api = request;
const serverHost = location.host;
const liveLayout = ref(
  typeof window !== "undefined" && window.innerWidth <= 800 ? "grid1" : "grid2",
);
async function act(key: string, fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = key;
  error.value = "";
  notice.value = "";
  try {
    await fn();
    await refresh();
  } catch (e) {
    error.value = e instanceof Error ? e.message : "操作未完成";
  } finally {
    busy.value = "";
  }
}
function go(value: string) {
  if (!validPages.value.includes(value)) return;
  deviceSelectionKey = "";
  if (deviceRoute.value) {
    resetReplay();
    watching.value = [];
  }
  deviceRoute.value = null;
  page.value = value;
  location.hash = value;
  window.scrollTo({ top: 0 });
  error.value = "";
  notice.value = "";
}
const runningJobCount = computed(
  () =>
    data.value.jobs.filter((j: Item) => ["running", "queued"].includes(j.state))
      .length,
);
const mobileTabs = computed(() => {
  if (isAdmin.value) {
    return [
      {
        id: "overview",
        label: "总览",
        icon: "overview",
        target: "overview",
        active: page.value === "overview",
        badge: 0,
        tone: "neutral",
      },
      {
        id: "devices",
        label: "设备",
        icon: "live",
        target: "devices",
        active: ["devices", "device"].includes(page.value),
        badge: devices.value.length,
        tone: "neutral",
      },
      {
        id: "live",
        label: "实时",
        icon: "eye",
        target: "live",
        active: page.value === "live",
        badge: 0,
        tone: "neutral",
      },
      {
        id: "storage",
        label: "存储",
        icon: "libraries",
        target: lastStoragePage.value,
        active: isStorageGroup.value,
        badge: runningJobCount.value,
        tone: "amber",
      },
      {
        id: "me",
        label: "我的",
        icon: "user",
        target: lastMePage.value,
        active: isMeGroup.value,
        badge: 0,
        tone: "neutral",
      },
    ];
  }
  return [
    {
      id: "devices",
      label: "设备",
      icon: "live",
      target: "devices",
      active: ["devices", "device"].includes(page.value),
      badge: devices.value.length,
      tone: "neutral",
    },
    {
      id: "live",
      label: "实时",
      icon: "eye",
      target: "live",
      active: page.value === "live",
      badge: 0,
      tone: "neutral",
    },
    {
      id: "me",
      label: "我的",
      icon: "user",
      target: "me",
      active: page.value === "me",
      badge: 0,
      tone: "neutral",
    },
  ];
});
async function triggerInstall() {
  try {
    const accepted = await installApp();
    if (accepted) notice.value = "正在将见家 NVR 安装到主屏幕";
  } catch {
    error.value = "安装未能完成，请通过浏览器菜单重试。";
  }
}
const channelName = (id: string) =>
  data.value.channels.find((c: Item) => c.id === id)?.name || id;
const libraryName = (id: string) =>
  data.value.libraries.find((l: Item) => l.id === id)?.name || "全部录像库";
const health = (id: string) =>
  data.value.health.find((h: Item) => h.id === id) || {};
const connection = (c: Item) => c.routes?.[health(c.id).stream] || c.transport;
const policy = (id: string) =>
  data.value.policies.find((p: Item) => p.id === id) || {
    id,
    enabled: false,
    library_id: data.value.settings.default_library,
    stream: "auto",
  };
const fmt = (date?: string, full = false) =>
  !date || date.startsWith("0001")
    ? "尚无记录"
    : new Date(date).toLocaleString(
        "zh-CN",
        full
          ? { hour12: false }
          : {
              hour: "2-digit",
              minute: "2-digit",
              second: "2-digit",
              hour12: false,
            },
      );
const bytes = (n = 0) =>
  n >= 1073741824
    ? (n / 1073741824).toFixed(1) + " GB"
    : n >= 1048576
      ? (n / 1048576).toFixed(1) + " MB"
      : (n / 1024).toFixed(0) + " KB";
const duration = (s: Item) =>
  Math.max(0, Math.round((+new Date(s.end) - +new Date(s.start)) / 1000)) +
  " 秒";
const names: Item = {
  idle: "录像暂停",
  unknown: "等待检测",
  receiving: "接收画面",
  recording: "录像正常",
  stalled: "录像停滞",
  unavailable: "连接异常",
  auth_required: "授权待验证",
  storage_unavailable: "录像库不可用",
  ready: "可用",
  unchecked: "待检测",
  needs_relink: "待关联",
  queued: "等待中",
  running: "进行中",
  completed: "已完成",
  failed: "失败",
  interrupted: "已中断",
  cancelled: "已停止",
  stopping: "正在停止",
  expired: "已过期",
  active: "待处理",
  notice: "提示",
  recovered: "已恢复",
  local: "本地目录",
  mount: "挂载目录",
  external: "外置存储",
  s3: "对象存储",
  webdav: "WebDAV",
  smb: "SMB 共享",
  passed: "通过",
  problem: "异常",
  recovery: "恢复",
};
const label = (s: string) => names[s] || s;
const badgeTone = (s?: string) => {
  if (
    [
      "recording",
      "receiving",
      "ready",
      "completed",
      "passed",
      "recovered",
    ].includes(s || "")
  )
    return "green";
  if (
    [
      "stalled",
      "auth_required",
      "needs_relink",
      "interrupted",
      "notice",
      "running",
    ].includes(s || "")
  )
    return "amber";
  if (
    [
      "unavailable",
      "storage_unavailable",
      "failed",
      "problem",
      "active",
    ].includes(s || "")
  )
    return "red";
  return "neutral";
};
const activeAlerts = computed(() =>
  data.value.alerts.filter((a: Item) => a.state === "active"),
);
const recoveredAlerts = computed(() =>
  data.value.alerts.filter((a: Item) => a.state === "recovered"),
);
const visibleAlerts = computed(() =>
  data.value.alerts
    .filter(
      (a: Item) =>
        showRecovered.value || a.state === "active" || a.state === "notice",
    )
    .sort((a: Item, b: Item) => +new Date(b.last) - +new Date(a.last)),
);
const visibleNotifications = computed(() =>
  [...data.value.notifications]
    .filter((n: Item) => ["ready", "read"].includes(n.state))
    .sort((a: Item, b: Item) => +new Date(b.created) - +new Date(a.created))
    .slice(0, 10),
);
async function clearAlertRecords(path: string) {
  await act("alert-cleanup", async () => {
    const result = await api(path, "DELETE");
    notice.value = path === "notifications"
      ? `已清除 ${result.notifications_deleted} 条通知`
      : `已清除 ${result.deleted} 条告警及 ${result.notifications_deleted} 条关联通知`;
  });
}
const jobNames: Item = {
  ingest: "分片归档",
  copy: "录像备份",
  snapshot: "配置与索引备份",
  replay: "录像回放",
  export: "录像导出",
  reindex: "索引重建",
};
const jobs = computed(() =>
  [...data.value.jobs].sort(
    (a: Item, b: Item) => +new Date(b.created) - +new Date(a.created),
  ),
);
const exportJobs = computed(() =>
  jobs.value
    .filter(
      (j: Item) =>
        j.kind === "export" &&
        j.owner === props.user.id &&
        (!selectedChannel.value || j.channel_id === selectedChannel.value),
    )
    .slice(0, 6),
);
const rangeChannel = computed(
  () => selectedChannel.value || activeSegment.value?.channel_id || "",
);
const deviceFilter = ref<"all" | "recording" | "attention">("all");
const deviceSummary = (d: Item) =>
  deviceHealthSummary(d.channels, data.value.health);
const deviceRecordingCount = (d: Item) => deviceSummary(d).recording;
const deviceHasIssue = (d: Item) => deviceSummary(d).hasIssue;
const deviceConnectionText = (d: Item) => {
  const routes = new Set(d.channels.map(connection));
  return routes.has("lan") && routes.has("relay") ? "局域网 / 中继"
    : routes.has("lan") ? "局域网直连"
    : routes.has("relay") ? "中继连接" : "自动匹配连接";
};
const filteredDevices = computed(() => {
  if (deviceFilter.value === "recording")
    return devices.value.filter((d) => deviceRecordingCount(d) > 0);
  if (deviceFilter.value === "attention")
    return devices.value.filter((d) => deviceHasIssue(d));
  return devices.value;
});
const attentionDeviceCount = computed(
  () => devices.value.filter((d) => deviceHasIssue(d)).length,
);
const replayTab = ref<"segments" | "export" | "bookmarks">("segments");
const locateOpen = ref(false);
const isToday = () => selectedDay.value === today();
function shiftDay(delta: number) {
  const base = new Date((selectedDay.value || today()) + "T12:00:00");
  base.setDate(base.getDate() + delta);
  const next = localDate(base.toISOString()).slice(0, 10);
  const maxDay = today();
  selectedDay.value = next > maxDay ? maxDay : next;
}
const filteredBookmarks = computed(() =>
  (data.value.bookmarks || []).filter(
    (m: Item) => !selectedChannel.value || m.channel_id === selectedChannel.value,
  ),
);
function openExportForActive() {
  if (activeSegment.value) {
    rangeStart.value = localDate(activeSegment.value.start);
    rangeEnd.value = localDate(activeSegment.value.end);
  }
  replayTab.value = "export";
  nextTick(() => document.getElementById("replay-tools")?.scrollIntoView({ block: "nearest" }));
}
let bookmarkRequest = 0;
async function jumpToBookmark(mark: Item) {
  const day = localDate(mark.start).slice(0, 10);
  selectedDay.value = day;
  selectedChannel.value = mark.channel_id;
  // Let filter watchers discard the previous playback before loading the target.
  await nextTick();
  if (
    !isReplayPage.value || selectedDay.value !== day ||
    selectedChannel.value !== mark.channel_id
  ) return;
  const sequence = ++bookmarkRequest;
  const loaded = await loadSegments();
  if (
    !loaded || sequence !== bookmarkRequest || !isReplayPage.value ||
    selectedDay.value !== day || selectedChannel.value !== mark.channel_id
  ) return;
  locateTime.value = localDate(mark.start);
  await locate();
  // Playback initially selects its whole segment; keep the saved bookmark range.
  if (sequence !== bookmarkRequest || !isReplayPage.value) return;
  rangeStart.value = localDate(mark.start);
  rangeEnd.value = localDate(mark.end);
}
const activeWatching = computed(() => {
  const ids = new Set(viewChannels.value.map((c: Item) => c.id));
  return watching.value.filter((id) => ids.has(id));
});
const allWatching = computed(
  () =>
    viewChannels.value.length > 0 &&
    viewChannels.value.every((c: Item) => watching.value.includes(c.id)),
);
const deviceCount = computed(
  () => new Set(data.value.channels.map((c: Item) => c.device_id)).size,
);
const recordingCount = computed(
  () => data.value.policies.filter((p: Item) => p.enabled).length,
);
const mediaCount = computed(
  () =>
    data.value.health.filter((h: Item) =>
      ["receiving", "recording"].includes(h.state),
    ).length,
);
const usedBytes = computed(() =>
  data.value.libraries.reduce((n: number, l: Item) => n + l.used_bytes, 0),
);
const filteredChannels = computed(() =>
  selectedChannel.value
    ? viewChannels.value.filter((c: Item) => c.id === selectedChannel.value)
    : viewChannels.value,
);
const dayStart = computed(() => new Date(selectedDay.value + "T00:00:00"));
const dayEnd = computed(() => {
  const d = new Date(dayStart.value);
  d.setDate(d.getDate() + 1);
  return d;
});
const gaps = computed(() => {
  const out: Item[] = [];
  for (const c of filteredChannels.value) {
    const list = segments.value
      .filter((s) => s.channel_id === c.id)
      .sort((a, b) => +new Date(a.start) - +new Date(b.start));
    for (let i = 1; i < list.length; i++) {
      const start = +new Date(list[i - 1].end),
        end = +new Date(list[i].start);
      if (end - start > 2000)
        out.push({
          channel: c.name,
          start: new Date(start).toISOString(),
          end: new Date(end).toISOString(),
        });
    }
  }
  return out;
});
function barStyle(s: Item) {
  const start = +dayStart.value,
    end = +dayEnd.value,
    a = Math.max(start, +new Date(s.start)),
    b = Math.min(end, +new Date(s.end));
  return {
    left: ((a - start) / (end - start)) * 100 + "%",
    width: Math.max(0.2, ((b - a) / (end - start)) * 100) + "%",
  };
}
async function refresh() {
  if (refreshing || disposed) return;
  refreshing = true;
  try {
    const v = await api("state");
    if (disposed) return;
    data.value = v;
    connected.value = true;
    const channelIDs = new Set(v.channels.map((c: Item) => c.id));
    if (watching.value.some((id) => !channelIDs.has(id))) {
      watching.value = watching.value.filter((id) => channelIDs.has(id));
    }
    if (!settingsLoaded) {
      Object.assign(settings, v.settings);
      settingsLoaded = true;
    }
    if (deviceRoute.value) applyDeviceSelection();
    else if (!selectionInitialized && v.channels.length) {
      selectedChannel.value = v.channels[0].id;
      selectionInitialized = true;
    }
    if (replayJob.value) {
      const j = v.jobs.find((j: Item) => j.id === replayJob.value);
      if (j) updateReplay(j);
    }
  } catch (e) {
    connected.value = false;
    if (loading.value)
      error.value = e instanceof Error ? e.message : "无法连接服务";
  } finally {
    refreshing = false;
    loading.value = false;
  }
}
async function loadSegments() {
  if (
    props.user.role === "viewer" ||
    (page.value === "device" && !activeDevice.value)
  )
    return false;
  const request = ++segmentRequest;
  try {
    const params = new URLSearchParams({
      channel: selectedChannel.value,
      library: selectedLibrary.value,
      from: dayStart.value.toISOString(),
      to: dayEnd.value.toISOString(),
    });
    const v = await api("segments?" + params);
    if (request !== segmentRequest || disposed || !isReplayPage.value) return false;
    segments.value = v.segments;
    truncated.value = v.truncated;
    return true;
  } catch (e) {
    if (request !== segmentRequest) return false;
    error.value = e instanceof Error ? e.message : "录像读取失败";
    return false;
  }
}
watch(
  [
    selectedDay,
    selectedChannel,
    selectedLibrary,
    isReplayPage,
    () => deviceRoute.value?.deviceId,
  ],
  () => {
    resetReplay();
    if (!loading.value && isReplayPage.value) loadSegments();
  },
);
function toggleWatch(id: string) {
  watching.value = watching.value.includes(id)
    ? watching.value.filter((v) => v !== id)
    : [...watching.value, id];
}
function watchDevice(deviceID: string) {
  openDevice(deviceID);
}
async function savePolicy(c: Item, changes: Item) {
  await act("policy-" + c.id, async () => {
    await api("channels/" + c.id + "/recording", "PUT", {
      ...policy(c.id),
      ...changes,
      stream: "auto",
    });
    notice.value = changes.enabled === false ? "录像已暂停" : "录像策略已保存";
  });
}
function resetReplay() {
  bookmarkRequest++;
  segmentRequest++;
  replayRequest++;
  playerSequence++;
  clearTimeout(replayTimer);
  hls?.destroy();
  hls = undefined;
  replayURL.value = "";
  replayJob.value = "";
  replayStatus.value = "";
  replayPending.value = false;
  activeSegment.value = undefined;
  segments.value = [];
  rangeStart.value = rangeEnd.value = "";
  prefetched = "";
}
function nativePlayback(s: Item) {
  const codec = {
    hevc: "hvc1.1.6.L153.B0",
    h265: "hvc1.1.6.L153.B0",
    h264: "avc1.640033",
  }[s.codec as string];
  return (
    !!codec &&
    !!document
      .createElement("video")
      .canPlayType(`video/mp4; codecs="${codec},mp4a.40.2"`)
  );
}
function updateReplay(j: Item) {
  if (j.id !== replayJob.value || replayFailed) return;
  const alreadyPlaying = !!replayURL.value;
  replayComplete.value = j.state === "completed";
  if (
    j.state === "completed" ||
    ((j.playback_format === "hls" || j.playback_mode === "stream") && j.ready && j.state === "running")
  ) {
    replayURL.value =
      API +
      "jobs/" +
      j.id +
      (j.playback_format === "hls" || j.playback_mode === "stream" ? "/hls/index.m3u8" : "/file");
    replayPending.value = false;
    replayStatus.value = "";
    if (alreadyPlaying && j.state === "completed" && isReplayPage.value)
      prefetchNext();
  } else if (["failed", "interrupted", "expired"].includes(j.state)) {
    if (
      j.state === "failed" &&
      replayMode.value === "native" &&
      activeSegment.value
    ) {
      playSegment(activeSegment.value, requestedSeek.value, "compatible");
      return;
    }
    replayPending.value = false;
    replayURL.value = "";
    replayStatus.value =
      j.error ||
      (j.state === "expired"
        ? "回放缓存已过期，请重试"
        : "回放准备失败，请重试");
  } else {
    replayPending.value = true;
    const elapsed = Math.max(
      0,
      Math.floor((Date.now() - replayStarted) / 1000),
    );
    const title =
      j.state === "queued"
        ? "等待播放任务"
        : replayMode.value === "native"
          ? "正在打开原画录像"
          : "当前浏览器需要兼容播放，正在转换";
    replayStatus.value = `${title}${j.progress ? ` · ${j.progress}%` : ""} · ${elapsed} 秒`;
  }
}
async function playSegment(s: Item, seek = 0, mode?: "native" | "compatible") {
  const sequence = ++replayRequest;
  clearTimeout(replayTimer);
  replayFailed = false;
  activeSegment.value = s;
  replayComplete.value = false;
  replayURL.value = "";
  replayJob.value = "";
  replayMode.value = mode || (nativePlayback(s) ? "native" : "compatible");
  replayOffset = replayMode.value === "compatible" ? seek : 0;
  requestedSeek.value = replayMode.value === "native" ? seek : 0;
  pendingNativeSeek = requestedSeek.value;
  replayStarted = Date.now();
  replayPending.value = true;
  replayStatus.value =
    replayMode.value === "native"
      ? "正在打开原画录像…"
      : "当前浏览器需要兼容播放，正在转换…";
  rangeStart.value = localDate(s.start);
  rangeEnd.value = localDate(s.end);
  try {
    const j = await api("jobs", "POST", {
      kind: "replay",
      source: s.locations[0].id,
      playback_mode: replayMode.value === "native" ? "native" : "stream",
      start:
        replayMode.value === "compatible" && seek > 0
          ? new Date(+new Date(s.start) + seek * 1000).toISOString()
          : undefined,
    });
    if (sequence !== replayRequest || disposed) return;
    replayJob.value = j.id;
    updateReplay(j);
    pollReplay(sequence, j.id);
  } catch (e) {
    if (sequence !== replayRequest || disposed) return;
    replayPending.value = false;
    replayStatus.value =
      e instanceof Error ? e.message : "回放请求失败，请重试";
  }
}
function playSelectedSegment(s: Item, seek = 0) {
  const pending = playSegment(s, seek);
  const sequence = replayRequest;
  nextTick(() => {
    if (!disposed && isReplayPage.value && sequence === replayRequest)
      document.getElementById("replay-player")?.scrollIntoView({ block: "start" });
  });
  return pending;
}
function pollReplay(sequence: number, id: string) {
  if (!replayPending.value || sequence !== replayRequest || disposed) return;
  replayTimer = setTimeout(async () => {
    try {
      const j = await api("jobs/" + id);
      if (sequence !== replayRequest || id !== replayJob.value || disposed)
        return;
      updateReplay(j);
    } catch (e) {
      if (sequence !== replayRequest || disposed) return;
      replayPending.value = false;
      replayStatus.value =
        e instanceof Error ? e.message : "播放状态读取失败，请重试";
    }
    pollReplay(sequence, id);
  }, 600);
}
let pendingNativeSeek = 0;
function applyReplaySeek() {
  const video = replayVideo.value;
  if (!video || !pendingNativeSeek) return;
  const seek = pendingNativeSeek;
  let available = false;
  for (let i = 0; i < video.seekable.length; i++) {
    if (video.seekable.start(i) <= seek && video.seekable.end(i) > seek) available = true;
  }
  if (!replayURL.value.endsWith(".m3u8") && Number.isFinite(video.duration) && video.duration > seek) available = true;
  if (available) {
    pendingNativeSeek = 0;
    video.currentTime = seek;
    video.play().catch(() => {});
  } else video.pause();
}
function replayError(event: Event) {
  const video = event.target as HTMLVideoElement;
  if (!activeSegment.value || !replayURL.value || video !== replayVideo.value)
    return;
  if (
    replayMode.value === "native" &&
    [3, 4].includes(video.error?.code || 0)
  ) {
    const seek =
      replayOffset + Math.max(requestedSeek.value, video.currentTime || 0);
    playSegment(activeSegment.value, seek, "compatible");
  } else {
    replayFailed = true;
    replayPending.value = false;
    replayStatus.value = "录像加载失败，请重试或切换兼容播放";
    replayURL.value = "";
  }
}
watch([replayURL, isReplayPage], async ([url, currentPage]) => {
  const sequence = ++playerSequence;
  hls?.destroy();
  hls = undefined;
  if (!url || !currentPage) return;
  await nextTick();
  const video = replayVideo.value;
  if (!video || sequence !== playerSequence || disposed) return;
  try {
    if (
      url.endsWith(".m3u8") &&
      !video.canPlayType("application/vnd.apple.mpegurl")
    ) {
      const { default: Hls } = await import("hls.js/light");
      if (sequence !== playerSequence || disposed) return;
      if (!Hls.isSupported())
        throw new Error(
          "此浏览器不支持兼容流，请使用新版 Safari、Chrome 或 Edge",
        );
      const instance = new Hls({
        startPosition: requestedSeek.value,
        liveDurationInfinity: true,
        backBufferLength: 30,
      });
      hls = instance;
      instance.on(Hls.Events.ERROR, (_event, data) => {
        if (data.fatal && sequence === playerSequence) {
          if (replayMode.value === "native" && activeSegment.value && (data.type === Hls.ErrorTypes.MEDIA_ERROR || data.details === "manifestIncompatibleCodecsError")) {
            playSegment(activeSegment.value, Math.max(requestedSeek.value, video.currentTime || 0), "compatible");
          } else {
            replayFailed = true;
            replayStatus.value = "录像加载失败，请重试";
            replayURL.value = "";
          }
        }
      });
      instance.on(Hls.Events.MANIFEST_PARSED, () => {
        if (!pendingNativeSeek) video.play().catch(() => {});
      });
      instance.loadSource(url);
      instance.attachMedia(video);
    } else {
      video.src = url;
      video.load();
      if (!pendingNativeSeek) video.play().catch(() => {});
    }
  } catch (e) {
    if (sequence !== playerSequence || disposed) return;
    replayFailed = true;
    replayStatus.value = e instanceof Error ? e.message : "播放器初始化失败";
    replayURL.value = "";
  }
});
async function prefetchNext() {
  if (!activeSegment.value) return;
  if (!replayComplete.value) return;
  const list = segments.value.filter(
    (s) => s.channel_id === activeSegment.value?.channel_id,
  );
  const next =
    list[list.findIndex((s) => s.id === activeSegment.value?.id) + 1];
  if (
    !next ||
    +new Date(next.start) - +new Date(activeSegment.value.end) > 2000
  )
    return;
  const mode = replayMode.value;
  const key = next.id + ":" + mode;
  if (prefetched === key) return;
  prefetched = key;
  try {
    await api("jobs", "POST", {
      kind: "replay",
      source: next.locations[0].id,
      playback_mode: mode === "native" ? "native" : "stream",
    });
  } catch {
    if (prefetched === key) prefetched = "";
  }
}
async function locate() {
  const time = +new Date(locateTime.value);
  const s = segments.value.find(
    (s) =>
      (!selectedChannel.value || s.channel_id === selectedChannel.value) &&
      +new Date(s.start) <= time &&
      +new Date(s.end) > time,
  );
  if (!s) {
    notice.value = "此时间没有已索引的录像，请选择绿色覆盖的时段。";
    return;
  }
  await playSelectedSegment(s, (time - +new Date(s.start)) / 1000);
}
async function saveBookmark() {
  await act("bookmark", async () => {
    await api("bookmarks", "POST", {
      channel_id: rangeChannel.value,
      title: bookmarkTitle.value,
      start: new Date(rangeStart.value).toISOString(),
      end: new Date(rangeEnd.value).toISOString(),
    });
    bookmarkTitle.value = "";
    notice.value = "录像时段已标记";
  });
}
function localDate(s: string) {
  const d = new Date(s);
  d.setMinutes(d.getMinutes() - d.getTimezoneOffset());
  return d.toISOString().slice(0, 23);
}
function adjacentSegment(step: number, continuous = false) {
  const list = segments.value.filter(
    (s) => s.channel_id === activeSegment.value?.channel_id,
  );
  const i = list.findIndex((s) => s.id === activeSegment.value?.id);
  const next = list[i + step];
  if (
    continuous &&
    next &&
    +new Date(next.start) - +new Date(activeSegment.value?.end) > 2000
  ) {
    notice.value = "后续录像存在缺口，连续播放已停止。选择下一片可继续。";
    return;
  }
  if (next) playSegment(next, 0, continuous ? replayMode.value : undefined);
}
async function submitJob(kind: string, params: Item = {}) {
  await act(kind, async () => {
    await api("jobs", "POST", { kind, ...params });
    notice.value = jobNames[kind] + "已加入任务队列";
    if (kind === "export") replayTab.value = "export";
  });
}
function newLibrary(l?: Item) {
  Object.keys(form).forEach((k) => delete form[k]);
  Object.assign(
    form,
    l
      ? { ...l, quota_gb: l.quota_bytes / 1073741824 }
      : {
          name: "",
          type: "local",
          path: "",
          endpoint: "",
          bucket: "",
          region: "us-east-1",
          prefix: "",
          credential_ref: "",
          share: "",
          domain: "",
          webdav_write_mode: "atomic",
          username: "",
          password: "",
          access_key: "",
          secret_key: "",
          session_token: "",
          path_style: true,
          writable: true,
          retention_days: 14,
          quota_gb: 100,
        },
  );
  if (form.type === "webdav" && !form.webdav_write_mode) form.webdav_write_mode = "atomic";
  modal.value = "library";
}
watch(
  modal,
  (value) => {
    if (value !== "library") {
      delete form.password;
      delete form.secret_key;
      delete form.session_token;
    }
  },
  { flush: "sync" },
);
function libraryAddress(l: Item) {
  if (l.type === "s3") return l.endpoint + "/" + l.bucket + "/" + l.prefix;
  if (l.type === "webdav") return l.endpoint + "/" + l.prefix;
  if (l.type === "smb") return l.endpoint + "/" + l.share + "/" + l.prefix;
  return l.path || "等待重新关联目录";
}
async function saveLibrary() {
  await act("library", async () => {
    const v: Item = {
      ...form,
      quota_bytes: Math.round(Number(form.quota_gb) * 1073741824),
    };
    delete v.quota_gb;
    if (v.type !== "webdav" && v.type !== "smb") { delete v.username; delete v.password; }
    if (v.type !== "webdav") delete v.webdav_write_mode;
    if (v.type !== "smb") { delete v.share; delete v.domain; }
    if (v.type !== "s3") {
      delete v.access_key; delete v.secret_key; delete v.session_token;
      delete v.has_session_token; delete v.clear_session_token;
    }
    await api(
      "libraries" + (form.id ? "/" + form.id : ""),
      form.id ? "PUT" : "POST",
      v,
    );
    modal.value = "";
    notice.value = "录像库已保存，请运行检测确认可用";
  });
}
function newBackup() {
  Object.keys(form).forEach((k) => delete form[k]);
  Object.assign(form, {
    name: "每日录像备份",
    source: data.value.settings.default_library,
    target:
      data.value.libraries.find(
        (l: Item) => l.id !== data.value.settings.default_library,
      )?.id || "",
    channel_id: "",
    interval_hours: 24,
    enabled: true,
  });
  modal.value = "backup";
}
async function saveBackup() {
  await act("backup-policy", async () => {
    await api("backup-policies", "POST", form);
    modal.value = "";
    notice.value = "备份策略已保存";
  });
}
async function previewRecovery(event: Event) {
  const f = (event.target as HTMLInputElement).files?.[0];
  if (!f) return;
  await act("recovery-preview", async () => {
    const v = new FormData();
    v.append("file", f);
    recovery.value = await api("recovery/preview", "POST", v);
  });
  if (fileInput.value) fileInput.value.value = "";
}
async function applyRecovery(id: string) {
  await act("restore", async () => {
    const v = await api("recovery/apply", "POST", { id });
    rollbackID.value = v.rollback_id;
    recovery.value = undefined;
    settingsLoaded = false;
    notice.value = "恢复完成。所有策略已暂停，请检查存储库后重新启用。";
  });
}
function keydown(e: KeyboardEvent) {
  if (e.key === "Escape") {
    modal.value = "";
    alertOpen.value = false;
  }
}
watch(
  [page, () => activeDevice.value?.name],
  () => {
    document.title =
      page.value === "device"
        ? (activeDevice.value?.name || "设备不可用") + " · 见家 NVR"
        : "见家 NVR · " + (titles[page.value]?.[0] || "我的设备");
  },
  { immediate: true },
);
onMounted(async () => {
  syncRoute();
  window.addEventListener("keydown", keydown);
  window.addEventListener("hashchange", syncRoute);
  await refresh();
  if (disposed) return;
  if (isReplayPage.value) loadSegments();
  timer = setInterval(async () => {
    await refresh();
    if (isReplayPage.value && ++refreshCount % 3 === 0) loadSegments();
  }, 3000);
});
onBeforeUnmount(() => {
  document.title = "见家 NVR · 小米摄像头";
  disposed = true;
  replayRequest++;
  playerSequence++;
  hls?.destroy();
  segmentRequest++;
  clearInterval(timer);
  clearTimeout(replayTimer);
  window.removeEventListener("keydown", keydown);
  window.removeEventListener("hashchange", syncRoute);
});
</script>

<template>
  <div class="app">
    <aside class="sidebar">
      <a
        class="brand"
        :href="isAdmin ? '#overview' : '#devices'"
        @click.prevent="go(isAdmin ? 'overview' : 'devices')"
        ><span class="brand-symbol">见</span
        ><span>见家<small>让时间留下来</small></span></a
      >
      <div class="nav-caption">我的空间</div>
      <nav aria-label="主要导航">
        <button
          v-for="t in tabs"
          :key="t[0]"
          :class="{
            selected:
              page === t[0] || (page === 'device' && t[0] === 'devices'),
          }"
          @click="go(t[0])"
        >
          <Icon :name="t[2]" class="nav-icon" />{{ t[1]
          }}<span v-if="t[0] === 'live'" class="nav-count">{{
            data.channels.length
          }}</span
          ><span
            v-else-if="t[0] === 'tasks' && runningJobCount"
            class="nav-count nav-count-amber"
            >{{ runningJobCount }}</span
          >
        </button>
      </nav>
      <div class="sidebar-foot">
        <span
          :class="['connection-dot', { offline: !connected || !isOnline }]"
        ></span
        >{{
          !isOnline
            ? "当前处于离线状态"
            : connected
              ? "本地引擎运行中"
              : "正在连接本地服务"
        }}<small>录像留在你选择的地方</small>
      </div>
    </aside>
    <main>
      <header class="topbar">
        <div class="topbar-desktop-crumb">
          <span class="space-label">我的摄像头</span
          ><span class="top-divider">/</span
          ><strong>{{ currentTabLabel }}</strong>
        </div>
        <div class="topbar-mobile-brand">
          <span class="brand-symbol mobile-brand-mark">见</span>
          <div class="mobile-brand-meta">
            <div class="mobile-brand-title">
              <span>{{ titles[page]?.[0] || currentTabLabel }}</span>
              <span
                :class="[
                  'connection-dot',
                  { offline: !connected || !isOnline },
                ]"
              ></span>
            </div>
            <small>{{
              !isOnline
                ? "浏览器网络不可用"
                : connected
                  ? "本地引擎运行中 · 自动匹配连接"
                  : "正在连接本地服务"
            }}</small>
          </div>
        </div>
        <div class="top-actions">
          <span class="local-pill">{{ serverHost }} · 本地访问</span>
          <button
            v-if="canInstall && !isStandalone"
            class="desktop-install-btn"
            @click="triggerInstall()"
          >
            <Icon name="install" />安装应用
          </button>
          <ThemeButton class="desktop-only-control" /><button
            v-if="isAdmin"
            class="icon-button"
            @click="alertOpen = true"
            aria-label="打开告警中心"
          >
            <Icon name="bell" /><span
              v-if="activeAlerts.length"
              class="alert-count"
              >{{ activeAlerts.length }}</span
            ></button
          ><span class="current-user desktop-only-control"
            ><span class="avatar">{{
              user.display.slice(0, 1).toUpperCase()
            }}</span
            ><span
              >{{ user.display }}<small>{{ roleLabel }}</small></span
            ></span
          ><button
            class="icon-button desktop-only-control"
            aria-label="退出登录"
            title="退出登录"
            @click="$emit('logout')"
          >
            <Icon name="logout" />
          </button>
        </div>
      </header>
      <div class="content">
        <div
          v-if="canInstall && !isStandalone && !installDismissed"
          class="pwa-install-banner"
        >
          <div class="pwa-install-copy">
            <strong>安装「见家 NVR」到主屏幕</strong>
            <span>全屏无地址栏，桌面图标一键查看实时与回放</span>
          </div>
          <div class="pwa-install-actions">
            <button class="primary" @click="triggerInstall()">安装</button>
            <button
              class="icon-button"
              aria-label="暂不提示安装"
              @click="dismissInstallBanner()"
            >
              <Icon name="close" />
            </button>
          </div>
        </div>
        <div
          v-if="isStorageGroup"
          class="mobile-segmented"
          role="tablist"
          aria-label="存储与任务分类"
        >
          <button
            v-for="sub in [
              ['libraries', '录像库'],
              ['backups', '备份策略'],
              ['tasks', '任务记录'],
            ]"
            :key="sub[0]"
            role="tab"
            :aria-selected="page === sub[0]"
            :class="{ selected: page === sub[0] }"
            @click="go(sub[0])"
          >
            {{ sub[1]
            }}<span
              v-if="sub[0] === 'tasks' && runningJobCount"
              class="segmented-badge"
              >{{ runningJobCount }}</span
            >
          </button>
        </div>
        <section
          v-if="isMeGroup"
          :class="[
            'panel mobile-me-card',
            { 'me-standalone-card': page === 'me' },
          ]"
          aria-label="本机账户与应用状态"
        >
          <div class="mobile-me-top">
            <div class="mobile-me-user">
              <span class="avatar">{{
                user.display.slice(0, 1).toUpperCase()
              }}</span>
              <div class="mobile-me-meta">
                <div class="mobile-me-name">
                  <strong>{{ user.display }}</strong>
                  <span class="badge green">{{ roleLabel }}</span>
                </div>
                <small>{{
                  isStandalone
                    ? "PWA 独立应用模式运行中"
                    : serverHost + " · 浏览器访问"
                }}</small>
              </div>
            </div>
            <button
              class="mobile-theme-toggle"
              @click="toggleTheme()"
              :aria-label="
                themeState === 'light' ? '切换深色主题' : '切换浅色主题'
              "
            >
              <Icon :name="themeState === 'light' ? 'moon' : 'sun'" />{{
                themeState === "light" ? "深色" : "浅色"
              }}
            </button>
          </div>
          <div v-if="canInstall && !isStandalone" class="mobile-me-pwa-row">
            <span>支持安装为独立桌面应用</span>
            <button class="soft-primary" @click="triggerInstall()">
              <Icon name="install" />添加到主屏幕
            </button>
          </div>
          <div
            v-else-if="isIosSafari && !isStandalone && supportsOfflineShell"
            class="mobile-me-pwa-tip"
          >
            点击 Safari 底部「分享 → 添加到主屏幕」即可全屏作为 App 使用
          </div>
          <div v-else-if="!supportsOfflineShell" class="mobile-me-pwa-tip">
            当前地址不支持离线应用；使用 HTTPS 访问后，可添加到主屏幕。
          </div>
        </section>
        <div
          v-if="isAdmin && isMeGroup"
          class="mobile-segmented"
          role="tablist"
          aria-label="系统与账号分类"
        >
          <button
            v-for="sub in [
              ['settings', '录像与系统'],
              ['accounts', '账号与设备'],
            ]"
            :key="sub[0]"
            role="tab"
            :aria-selected="page === sub[0]"
            :class="{ selected: page === sub[0] }"
            @click="go(sub[0])"
          >
            {{ sub[1] }}
          </button>
        </div>
        <div v-if="page !== 'device'" class="page-heading">
          <div>
            <div class="eyebrow">
              JIANJIA ·
              {{
                new Date().toLocaleDateString("zh-CN", {
                  month: "long",
                  day: "numeric",
                  weekday: "long",
                })
              }}
            </div>
            <h1>{{ titles[page]?.[0] || "见家" }}</h1>
            <p>{{ titles[page]?.[1] }}</p>
          </div>
          <button
            v-if="page === 'libraries'"
            class="primary"
            @click="newLibrary()"
          >
            <Icon name="plus" />添加录像库</button
          ><button
            v-if="page === 'backups'"
            class="primary"
            @click="newBackup()"
          >
            <Icon name="plus" />新建备份策略</button
          ><button v-if="page === 'overview'" @click="go('live')">
            查看实时画面
          </button>
        </div>
        <div v-if="error" class="message error" role="alert">
          {{ error }}<button @click="error = ''">关闭</button>
        </div>
        <div v-if="notice" class="message success" role="status">
          {{ notice }}<button @click="notice = ''">关闭</button>
        </div>
        <div v-if="(!connected || !isOnline) && !loading" class="message error">
          {{
            !isOnline
              ? "浏览器网络不可用，当前显示最后一次获取的状态；摄像头与录像状态以服务恢复后为准。"
              : "与本地服务的连接已中断，显示的是最后一次成功获取的状态。"
          }}
        </div>
        <DeviceHeader
          v-if="page === 'device' && activeDevice && deviceRoute"
          :device="activeDevice"
          :route="deviceRoute"
          :role="user.role"
          :channel="selectedChannel"
          :health="data.health"
          @back="backToDevices"
          @channel="deviceChannel"
        />
        <div v-if="loading" class="empty panel">
          正在读取本地设备与录像信息…
        </div>

        <template v-else-if="contentPage === 'unavailable'">
          <section class="panel empty">
            <h2>设备不存在或无访问权限</h2>
            <p>设备可能已移除，或管理员调整了你的通道权限。</p>
            <button @click="backToDevices">返回设备列表</button>
          </section>
        </template>
        <template
          v-else-if="
            page === 'device' &&
            activeDevice &&
            ['controls', 'settings'].includes(contentPage || '') &&
            isAdmin
          "
        >
          <DeviceOperations
            :device="activeDevice"
            :channel="selectedChannel"
            :section="contentPage || ''"
            :policies="data.policies"
            :health="data.health"
            :libraries="data.libraries"
            :busy="!!busy"
            @save="savePolicy"
          />
        </template>
        <template v-else-if="page === 'devices'">
          <div v-if="!devices.length" class="panel empty">
            <span class="large-clock"><Icon name="live" /></span>
            <h2>还没有可访问的设备</h2>
            <p>
              {{
                isAdmin
                  ? "从小米账号导入摄像头后，即可查看设备实时画面与历史录像。"
                  : "请联系管理员接入并分配设备。"
              }}
            </p>
            <button v-if="isAdmin" class="primary" @click="go('accounts')">
              导入设备
            </button>
          </div>
          <template v-else>
            <div class="device-summary-bar panel">
              <div class="device-summary-metrics">
                <span class="device-metric-pill"
                  ><strong>{{ devices.length }}</strong> 台设备</span
                >
                <span class="device-metric-pill green"
                  ><strong>{{
                    devices.filter((d) => deviceRecordingCount(d) > 0).length
                  }}</strong>
                  台录像中</span
                >
                <span
                  v-if="attentionDeviceCount"
                  class="device-metric-pill amber"
                  ><strong>{{ attentionDeviceCount }}</strong> 台需关注</span
                >
              </div>
              <div class="device-summary-controls">
                <div
                  class="layout-switch"
                  role="group"
                  aria-label="设备状态筛选"
                >
                  <button
                    v-for="item in [
                      ['all', '全部'],
                      ['recording', '录像中'],
                      ['attention', '需关注'],
                    ]"
                    :key="item[0]"
                    :class="{ selected: deviceFilter === item[0] }"
                    :aria-pressed="deviceFilter === item[0]"
                    @click="deviceFilter = item[0] as any"
                  >
                    {{ item[1] }}
                  </button>
                </div>
                <button class="soft-primary" @click="go('live')">
                  <Icon name="live" />多画面实况
                </button>
              </div>
            </div>
            <div v-if="!filteredDevices.length" class="panel empty compact">
              当前筛选条件下没有匹配的设备。
              <button class="text-button" @click="deviceFilter = 'all'">
                查看全部设备
              </button>
            </div>
            <section v-else class="device-grid">
              <article
                v-for="d in filteredDevices"
                :key="d.id"
                class="panel device-card"
              >
                <a
                  :href="deviceHash(d.id)"
                  class="device-card-stage"
                  :aria-label="'打开设备 ' + d.name + ' 实时画面'"
                >
                  <span class="device-stage-lens">{{
                    d.channels.length > 1
                      ? `双镜头 · ${d.channels.length} 路`
                      : "单镜头"
                  }}</span>
                  <span class="device-stage-conn">
                    <span
                      :class="[
                        'lens-status-dot',
                        deviceHasIssue(d)
                          ? 'amber'
                          : deviceRecordingCount(d)
                            ? 'green'
                            : 'neutral',
                      ]"
                    ></span
                    >{{ deviceConnectionText(d) }}
                  </span>
                  <span class="preview-reticle"><Icon name="play" /></span>
                  <span class="preview-caption">进入实时画面</span>
                </a>
                <div class="device-card-info">
                  <div class="device-card-title-row">
                    <div>
                      <a :href="deviceHash(d.id)"
                        ><h2>{{ d.name }}</h2></a
                      >
                      <p class="muted">{{ d.model || "小米摄像头" }}</p>
                    </div>
                    <span
                      :class="[
                        'badge',
                        deviceHasIssue(d)
                          ? 'amber'
                          : deviceRecordingCount(d)
                            ? 'green'
                            : 'neutral',
                      ]"
                    >
                      {{
                        deviceSummary(d).label
                      }}
                    </span>
                  </div>
                  <div class="device-channel-list">
                    <div
                      v-for="c in d.channels"
                      :key="c.id"
                      class="device-channel-row"
                    >
                      <span class="device-channel-name">
                        <span
                          :class="[
                            'lens-status-dot',
                            badgeTone(health(c.id).state),
                          ]"
                        ></span>
                        {{ d.channels.length > 1 ? `镜头 ${c.lens}` : "主画面" }}
                        <small v-if="user.role !== 'viewer'">{{
                          policy(c.id).enabled
                            ? libraryName(policy(c.id).library_id)
                            : "未启用录像"
                        }}</small>
                      </span>
                      <span
                        :class="['badge', badgeTone(health(c.id).state)]"
                        >{{ label(health(c.id).state) }}</span
                      >
                    </div>
                  </div>
                </div>
                <nav class="device-card-actions" :aria-label="d.name + ' 功能'">
                  <a :href="deviceHash(d.id)"
                    ><Icon name="live" /><span>实时</span></a
                  ><a
                    v-if="user.role !== 'viewer'"
                    :href="deviceHash(d.id, 'recordings')"
                    ><Icon name="recordings" /><span>回放</span></a
                  ><a v-if="isAdmin" :href="deviceHash(d.id, 'controls')"
                    ><Icon name="sliders" /><span>控制</span></a
                  >
                </nav>
              </article>
            </section>
          </template>
        </template>
        <template v-else-if="page === 'overview'">
          <section class="stat-grid" aria-label="运行概况">
            <article class="stat">
              <Icon class="stat-icon" name="live" /><span>已接入设备</span
              ><strong
                >{{ deviceCount
                }}<small>台 / {{ data.channels.length }} 个通道</small></strong
              >
              <p>双镜头分别管理，共用设备</p>
            </article>
            <article class="stat">
              <Icon class="stat-icon" name="shieldCheck" /><span>正在录像</span
              ><strong
                >{{ recordingCount
                }}<small>/ {{ data.channels.length }} 通道</small></strong
              >
              <p>{{ mediaCount }} 个通道正在接收画面</p>
            </article>
            <article class="stat">
              <Icon class="stat-icon" name="libraries" /><span>录像占用</span
              ><strong>{{ bytes(usedBytes) }}</strong>
              <p>分布在 {{ data.libraries.length }} 个录像库</p>
            </article>
            <article class="stat">
              <Icon class="stat-icon" name="alertTriangle" /><span
                >需要关注</span
              ><strong :class="{ warn: activeAlerts.length }"
                >{{ activeAlerts.length }}<small>项异常</small></strong
              ><button class="text-button" @click="alertOpen = true">
                打开告警中心
              </button>
            </article>
          </section>
          <div class="section-heading">
            <h2>
              摄像头通道
              <span class="badge neutral">{{ data.channels.length }}</span>
            </h2>
            <button class="text-button" @click="go('settings')">
              管理录像策略
            </button>
          </div>
          <div
            v-if="!data.channels.length"
            class="empty panel"
            style="margin-bottom: 28px"
          >
            <span class="large-clock"><Icon name="live" /></span>
            还没有已导入的摄像头
            <p>授权小米账号后，选择需要接入的摄像头即可开始观看与录像。</p>
            <button v-if="isAdmin" class="primary" @click="go('accounts')">
              前往账号管理导入
            </button>
          </div>
          <section v-else class="camera-grid">
            <article
              class="camera-card panel"
              v-for="c in data.channels"
              :key="c.id"
            >
              <button
                class="camera-preview"
                @click="watchDevice(c.device_id)"
                :aria-label="'查看 ' + c.name + ' 实时画面'"
              >
                <span class="preview-reticle"><Icon name="play" /></span
                ><span class="preview-caption">查看实时画面</span
                ><span class="lens-tag">镜头 {{ c.lens }}</span>
              </button>
              <div class="camera-info">
                <div>
                  <h3>{{ c.name }}</h3>
                  <span class="muted">{{
                    connection(c) === "lan" ? "局域网直连" : "中继连接"
                  }}</span>
                </div>
                <span :class="['badge', badgeTone(health(c.id).state)]">{{
                  label(health(c.id).state)
                }}</span>
              </div>
              <div class="camera-bottom">
                <span>{{
                  policy(c.id).enabled
                    ? libraryName(policy(c.id).library_id)
                    : "尚未启用录像"
                }}</span
                ><button
                  class="text-button"
                  @click="openDevice(c.device_id || c.id, 'recordings', c.id)"
                >
                  回放
                </button>
              </div>
            </article>
          </section>
          <div class="two-column">
            <section class="panel padded">
              <div class="section-heading">
                <h2>录像与备份</h2>
                <button class="text-button" @click="go('backups')">
                  全部任务
                </button>
              </div>
              <div v-if="!jobs.length" class="empty compact">
                还没有任务。启用录像后，完成的分片会自动归档。
              </div>
              <div v-for="j in jobs.slice(0, 4)" :key="j.id" class="list-row">
                <div>
                  <strong>{{ jobNames[j.kind] }}</strong
                  ><small>{{ fmt(j.created, true) }}</small>
                </div>
                <span :class="['badge', badgeTone(j.state)]">{{
                  label(j.state)
                }}</span>
              </div>
            </section>
            <section class="panel padded">
              <div class="section-heading">
                <h2>值得留意</h2>
                <button class="text-button" @click="alertOpen = true">
                  告警中心
                </button>
              </div>
              <div v-if="!activeAlerts.length" class="empty compact">
                <span class="check-circle"><Icon name="check" /></span
                >目前没有未恢复的异常
              </div>
              <div
                v-for="a in activeAlerts.slice(0, 3)"
                :key="a.id"
                class="alert-row"
              >
                <span class="warning-mark"><Icon name="alertTriangle" /></span>
                <div>
                  <strong>{{ a.message }}</strong
                  ><small
                    >{{ fmt(a.last, true) }} · 已合并 {{ a.count }} 次</small
                  >
                </div>
              </div>
            </section>
          </div>
        </template>

        <template v-else-if="contentPage === 'live'">
          <div
            v-if="page !== 'device' || viewChannels.length > 1"
            class="live-toolbar panel"
          >
            <div class="live-toolbar-left">
              <div class="layout-switch" role="group" aria-label="画面布局">
                <button
                  v-for="layout in page === 'device'
                    ? [
                        ['grid1', '单列'],
                        ['grid2', '双镜头并排'],
                      ]
                    : [
                        ['grid1', '单画面'],
                        ['grid2', '双列'],
                        ['grid3', '三列'],
                      ]"
                  :key="layout[0]"
                  :class="[
                    { selected: liveLayout === layout[0] },
                    layout[0] === 'grid3' ? 'desktop-only-layout' : '',
                  ]"
                  @click="liveLayout = layout[0]"
                >
                  {{ layout[1] }}
                </button>
              </div>
              <span class="muted"
                >已打开 {{ activeWatching.length }} /
                {{ viewChannels.length }} · 默认静音</span
              >
            </div>
            <div class="live-toolbar-actions">
              <button v-if="activeWatching.length" @click="watching = []">
                关闭全部
              </button>
              <button
                class="primary"
                :disabled="!viewChannels.length || allWatching"
                @click="watching = viewChannels.map((c: Item) => c.id)"
              >
                <Icon name="play" />{{
                  page === "device" ? "打开全部镜头" : "打开全部画面"
                }}
              </button>
            </div>
          </div>
          <div v-if="!viewChannels.length" class="empty panel">
            <span class="large-clock"><Icon name="live" /></span>
            还没有可观看的摄像头
            <p>
              {{
                isAdmin
                  ? "先在账号管理中授权小米账号并导入摄像头。"
                  : "请联系管理员接入并分配摄像头通道。"
              }}
            </p>
            <button v-if="isAdmin" class="primary" @click="go('accounts')">
              前往账号管理
            </button>
          </div>
          <section
            v-else
            :class="[
              'live-grid',
              page === 'device' && viewChannels.length === 1
                ? 'grid1 device-single-live'
                : liveLayout,
            ]"
          >
            <article
              class="panel live-card"
              v-for="c in viewChannels"
              :key="c.id"
            >
              <div class="section-heading">
                <div>
                  <h2>
                    <a :href="deviceHash(c.device_id || c.id, 'live', c.id)">{{
                      c.name
                    }}</a>
                  </h2>
                  <span class="muted">{{ c.model }} · 镜头 {{ c.lens }}</span>
                </div>
                <button
                  :class="{ 'soft-primary': !watching.includes(c.id) }"
                  @click="toggleWatch(c.id)"
                >
                  <Icon v-if="!watching.includes(c.id)" name="play" />{{
                    watching.includes(c.id) ? "关闭画面" : "打开画面"
                  }}
                </button>
              </div>
              <div class="live-screen">
                <Player v-if="watching.includes(c.id)" :channel="c.id" /><button
                  v-else
                  class="screen-button"
                  @click="toggleWatch(c.id)"
                >
                  <span class="play-symbol"><Icon name="play" /></span
                  >点击打开实时画面
                </button>
              </div>
              <CameraControls
                v-if="isAdmin && page !== 'device' && watching.includes(c.id)"
                :channel="c.id"
              />
              <div class="live-footer">
                <span
                  >{{ connection(c) === "lan" ? "局域网" : "中继" }} ·
                  {{ label(health(c.id).state) }}</span
                >
                <div class="live-footer-actions">
                  <button
                    class="text-button"
                    @click="watchDevice(c.device_id)"
                    v-if="
                      viewChannels.filter(
                        (v: Item) => v.device_id === c.device_id,
                      ).length > 1
                    "
                  >
                    同时打开双镜头</button
                  ><button
                    v-if="user.role !== 'viewer'"
                    class="text-button"
                    @click="openDevice(c.device_id || c.id, 'recordings', c.id)"
                  >
                    录像回放
                  </button>
                </div>
              </div>
            </article>
          </section>
        </template>

        <template v-else-if="isReplayPage">
          <div class="panel replay-toolbar">
            <div class="replay-toolbar-main">
              <div class="replay-date-group" role="group" aria-label="选择录像日期">
                <button
                  class="icon-button"
                  aria-label="前一天"
                  title="前一天"
                  @click="shiftDay(-1)"
                >
                  <Icon name="chevronLeft" />
                </button>
                <input
                  type="date"
                  aria-label="录像日期"
                  :max="today()"
                  v-model="selectedDay"
                />
                <button
                  class="icon-button"
                  aria-label="后一天"
                  title="后一天"
                  :disabled="isToday()"
                  @click="shiftDay(1)"
                >
                  <Icon name="chevronRight" />
                </button>
                <button
                  v-if="!isToday()"
                  class="replay-today-btn"
                  @click="selectedDay = today()"
                >
                  今天
                </button>
              </div>
              <div class="replay-field replay-lib-field">
                <select aria-label="选择录像库" v-model="selectedLibrary">
                  <option value="">全部录像库</option>
                  <option v-for="l in data.libraries" :key="l.id" :value="l.id">
                    {{ l.name }}
                  </option>
                </select>
              </div>
              <div class="replay-toolbar-actions">
                <button
                  :class="{ 'soft-primary': locateOpen }"
                  @click="locateOpen = !locateOpen"
                >
                  <Icon name="search" />精准定位
                </button>
                <button
                  class="icon-button"
                  aria-label="刷新索引"
                  title="刷新索引"
                  @click="loadSegments()"
                >
                  <Icon name="refresh" />
                </button>
              </div>
            </div>
            <div v-if="locateOpen" class="replay-locate-drawer">
              <label>
                <span>定位至精确时间点</span>
                <input
                  type="datetime-local"
                  step="0.001"
                  v-model="locateTime"
                />
              </label>
              <button
                class="primary"
                :disabled="!locateTime || !!busy"
                @click="locate()"
              >
                定位并播放
              </button>
            </div>
          </div>

          <div v-if="truncated" class="message error">
            本次返回了 10,000 个分片，请缩小日期或摄像头范围。
          </div>

          <div class="replay-workspace">
            <div class="replay-stage-col">
              <section id="replay-player" class="panel replay-player-card">
                <div class="replay-screen">
                  <video
                    v-if="replayURL"
                    ref="replayVideo"
                    controls
                    playsinline
                    @error="replayError"
                    @loadeddata="applyReplaySeek(); prefetchNext()"
                    @loadedmetadata="applyReplaySeek()"
                    @durationchange="applyReplaySeek()"
                    @progress="applyReplaySeek()"
                    @ended="adjacentSegment(1, true)"
                  ></video>
                  <div v-else class="replay-placeholder">
                    <span v-if="!activeSegment" class="large-clock"><Icon name="recordings" /></span>
                    <strong>{{
                      replayStatus ||
                      (segments.length
                        ? "点击下方时间轴或右侧分片开始播放"
                        : "当前日期暂无已索引录像")
                    }}</strong>
                    <p>支持原画时直接播放，仅在浏览器需要时自动转码。</p>
                    <div
                      v-if="
                        activeSegment &&
                        (!replayPending || replayMode === 'native')
                      "
                      class="replay-actions"
                    >
                      <button
                        v-if="activeSegment && !replayPending"
                        class="primary"
                        @click="
                          playSegment(
                            activeSegment,
                            replayOffset + requestedSeek,
                            replayMode,
                          )
                        "
                      >
                        重试播放
                      </button>
                      <button
                        v-if="activeSegment && replayMode === 'native'"
                        @click="
                          playSegment(
                            activeSegment,
                            requestedSeek,
                            'compatible',
                          )
                        "
                      >
                        切换兼容播放
                      </button>
                    </div>
                  </div>
                </div>
                <div class="replay-control-bar">
                  <div class="replay-now-playing">
                    <div class="replay-now-title">
                      <strong>{{
                        activeSegment
                          ? channelName(activeSegment.channel_id)
                          : "等待选择录像分片"
                      }}</strong>
                      <span
                        v-if="activeSegment"
                        :class="[
                          'badge',
                          replayMode === 'native' ? 'green' : 'amber',
                        ]"
                      >
                        {{
                          replayMode === "native" ? "原画直出" : "兼容 720p"
                        }}
                      </span>
                    </div>
                    <small>{{
                      activeSegment
                        ? `${fmt(activeSegment.start, true)} — ${fmt(activeSegment.end)} · ${activeSegment.codec.toUpperCase()} · ${duration(activeSegment)}`
                        : "绿色区间表示已有录像，点击任意分片即可定位回放"
                    }}</small>
                  </div>
                  <div class="replay-control-actions">
                    <button
                      :disabled="!activeSegment || !!busy"
                      @click="adjacentSegment(-1)"
                    >
                      <Icon name="chevronLeft" />上一片
                    </button>
                    <button
                      :disabled="!activeSegment || !!busy"
                      @click="adjacentSegment(1)"
                    >
                      下一片<Icon name="chevronRight" />
                    </button>
                    <button
                      v-if="
                        activeSegment && replayURL && replayMode === 'native'
                      "
                      @click="
                        playSegment(
                          activeSegment,
                          replayVideo?.currentTime || requestedSeek,
                          'compatible',
                        )
                      "
                    >
                      兼容播放
                    </button>
                    <button
                      v-if="activeSegment"
                      class="soft-primary"
                      @click="openExportForActive()"
                    >
                      <Icon name="scissors" />裁切此段
                    </button>
                    <a
                      v-if="activeSegment?.locations?.length"
                      :href="
                        API +
                        'media/' +
                        activeSegment.locations[0].id +
                        '/original'
                      "
                      class="button-link"
                      title="下载当前原始录像文件"
                    >
                      <Icon name="download" />原画
                    </a>
                  </div>
                </div>
              </section>

              <section class="panel replay-timeline-card">
                <div class="replay-timeline-head">
                  <div class="replay-timeline-title">
                    <h2>24 小时时间轴</h2>
                    <span class="badge neutral">{{ segments.length }} 片</span>
                    <span v-if="gaps.length" class="badge amber">
                      {{ gaps.length }} 处缺口 (&gt;2s)
                    </span>
                  </div>
                  <div class="replay-timeline-legend">
                    <span><i class="legend-dot seg"></i>已录像</span>
                    <span><i class="legend-dot active"></i>当前播放</span>
                  </div>
                </div>
                <div class="timeline replay-timeline">
                  <div class="time-labels">
                    <span v-for="n in 7" :key="n"
                      >{{ String((n - 1) * 4).padStart(2, "0") }}:00</span
                    >
                  </div>
                  <div
                    class="timeline-row"
                    v-for="c in filteredChannels"
                    :key="c.id"
                  >
                    <span :title="c.name">{{ c.name }}</span>
                    <div class="time-track">
                      <button
                        v-for="s in segments.filter(
                          (s) => s.channel_id === c.id,
                        )"
                        :key="s.id"
                        :style="barStyle(s)"
                        :class="{ active: activeSegment?.id === s.id }"
                        @click="playSelectedSegment(s)"
                        :aria-label="c.name + ' ' + fmt(s.start) + ' 录像'"
                        :title="fmt(s.start) + ' · ' + duration(s)"
                      ></button>
                    </div>
                  </div>
                </div>
              </section>
            </div>

            <aside class="replay-side-col">
              <section id="replay-tools" class="panel replay-side-panel">
                <div
                  class="replay-side-tabs"
                  role="tablist"
                  aria-label="回放工具与列表"
                >
                  <button
                    role="tab"
                    :aria-selected="replayTab === 'segments'"
                    :class="{ selected: replayTab === 'segments' }"
                    @click="replayTab = 'segments'"
                  >
                    分片
                    <span class="side-tab-count">{{ segments.length }}</span>
                  </button>
                  <button
                    role="tab"
                    :aria-selected="replayTab === 'export'"
                    :class="{ selected: replayTab === 'export' }"
                    @click="replayTab = 'export'"
                  >
                    裁切导出
                    <span v-if="exportJobs.length" class="side-tab-count">{{
                      exportJobs.length
                    }}</span>
                  </button>
                  <button
                    role="tab"
                    :aria-selected="replayTab === 'bookmarks'"
                    :class="{ selected: replayTab === 'bookmarks' }"
                    @click="replayTab = 'bookmarks'"
                  >
                    书签
                    <span
                      v-if="filteredBookmarks.length"
                      class="side-tab-count"
                      >{{ filteredBookmarks.length }}</span
                    >
                  </button>
                </div>

                <!-- Tab 1: 分片列表 -->
                <div
                  v-if="replayTab === 'segments'"
                  class="replay-side-body replay-segments-body"
                >
                  <div v-if="!segments.length" class="empty compact">
                    <span class="large-clock"><Icon name="recordings" /></span>
                    这一天还没有录像
                    <p>启用摄像头录像后，完成的分片会出现在这里。</p>
                  </div>
                  <template v-else>
                    <div class="replay-side-list">
                      <div
                        v-for="s in [...segments].reverse().slice(0, 100)"
                        :key="s.id"
                        :class="[
                          'replay-seg-item',
                          { active: activeSegment?.id === s.id },
                        ]"
                      >
                        <button
                          class="segment-play"
                          :disabled="!!busy"
                          @click="playSelectedSegment(s)"
                          :aria-label="'播放 ' + fmt(s.start)"
                        >
                          <Icon name="play" />
                        </button>
                        <button
                          class="replay-seg-main"
                          :disabled="!!busy"
                          @click="playSelectedSegment(s)"
                        >
                          <strong>{{ fmt(s.start) }} — {{ fmt(s.end) }}</strong>
                          <small
                            >{{ channelName(s.channel_id) }} ·
                            {{ s.codec.toUpperCase() }} · {{ duration(s) }}</small
                          >
                          <div class="replay-seg-tags">
                            <span
                              v-for="loc in s.locations"
                              :key="loc.id"
                              class="badge neutral"
                              >{{ libraryName(loc.library_id) }}</span
                            >
                          </div>
                        </button>
                        <a
                          :href="API + 'media/' + s.locations[0].id + '/original'"
                          class="icon-button replay-seg-dl"
                          aria-label="下载原始文件"
                          title="下载原始文件"
                        >
                          <Icon name="download" />
                        </a>
                      </div>
                    </div>
                    <p v-if="segments.length > 100" class="replay-side-foot">
                      列表展示最新 100 片，时间轴包含当日全部分片。
                    </p>
                  </template>
                </div>

                <!-- Tab 2: 裁切导出 & 我的导出文件 -->
                <div v-else-if="replayTab === 'export'" class="replay-side-body">
                  <div class="replay-tool-section">
                    <div class="replay-tool-head">
                      <h3>按时段裁切导出 MP4</h3>
                      <button
                        v-if="activeSegment"
                        class="text-button"
                        @click="openExportForActive()"
                      >
                        填入当前分片
                      </button>
                    </div>
                    <p class="muted">
                      按实际时间裁切封装；包含缺口的范围需分段导出。
                    </p>
                    <div class="replay-tool-form">
                      <label>
                        <span>开始时间</span>
                        <input
                          type="datetime-local"
                          step="0.001"
                          v-model="rangeStart"
                        />
                      </label>
                      <label>
                        <span>结束时间</span>
                        <input
                          type="datetime-local"
                          step="0.001"
                          v-model="rangeEnd"
                        />
                      </label>
                      <button
                        class="primary"
                        :disabled="
                          !rangeChannel ||
                          !rangeStart ||
                          !rangeEnd ||
                          !!busy
                        "
                        @click="
                          submitJob('export', {
                            channel_id: rangeChannel,
                            start: new Date(rangeStart).toISOString(),
                            end: new Date(rangeEnd).toISOString(),
                          })
                        "
                      >
                        <Icon name="download" />生成导出文件
                      </button>
                      <small v-if="!rangeChannel" class="muted"
                        >请先选择摄像头或播放一段录像。</small
                      >
                    </div>
                  </div>
                  <div class="replay-tool-section">
                    <div class="replay-tool-head">
                      <h3>我的导出文件</h3>
                      <span class="muted">最近 6 项</span>
                    </div>
                    <div v-if="!exportJobs.length" class="empty compact">
                      还没有导出记录
                    </div>
                    <div v-else class="replay-compact-list">
                      <div
                        v-for="j in exportJobs"
                        :key="j.id"
                        class="replay-compact-row"
                      >
                        <div class="replay-compact-info">
                          <strong>{{ channelName(j.channel_id) }}</strong>
                          <small
                            >{{ fmt(j.start) }} — {{ fmt(j.end) }} ·
                            {{ j.error || label(j.state) }}</small
                          >
                        </div>
                        <a
                          v-if="j.state === 'completed'"
                          class="button-link"
                          :href="API + 'jobs/' + j.id + '/file'"
                          ><Icon name="download" />MP4</a
                        >
                        <span
                          v-else
                          :class="[
                            'badge',
                            j.state === 'failed' ? 'red' : 'neutral',
                          ]"
                          >{{ label(j.state) }}</span
                        >
                      </div>
                    </div>
                  </div>
                </div>

                <!-- Tab 3: 时段书签 -->
                <div v-else class="replay-side-body">
                  <div class="replay-tool-section">
                    <div class="replay-tool-head">
                      <h3>新增时段书签</h3>
                    </div>
                    <p class="muted">
                      记录重要时刻便于快速定位；标记不会延长录像保留期。
                    </p>
                    <div class="replay-tool-form">
                      <label>
                        <span>标记名称</span>
                        <input
                          v-model="bookmarkTitle"
                          maxlength="200"
                          placeholder="例如：门口来访、快递签收"
                        />
                      </label>
                      <div class="field-pair">
                        <label>
                          <span>开始</span>
                          <input
                            type="datetime-local"
                            step="0.001"
                            v-model="rangeStart"
                          />
                        </label>
                        <label>
                          <span>结束</span>
                          <input
                            type="datetime-local"
                            step="0.001"
                            v-model="rangeEnd"
                          />
                        </label>
                      </div>
                      <button
                        class="primary"
                        :disabled="
                          !bookmarkTitle.trim() ||
                          !rangeChannel ||
                          !rangeStart ||
                          !rangeEnd ||
                          !!busy
                        "
                        @click="saveBookmark()"
                      >
                        <Icon name="bookmark" />保存此时段书签
                      </button>
                    </div>
                  </div>
                  <div class="replay-tool-section">
                    <div class="replay-tool-head">
                      <h3>已标记的时段</h3>
                      <span class="muted">{{ filteredBookmarks.length }} 条</span>
                    </div>
                    <div v-if="!filteredBookmarks.length" class="empty compact">
                      还没有已标记的时段
                    </div>
                    <div v-else class="replay-compact-list">
                      <div
                        v-for="mark in filteredBookmarks"
                        :key="mark.id"
                        class="replay-compact-row bookmark-item"
                      >
                        <div class="replay-compact-info">
                          <strong>{{ mark.title }}</strong>
                          <small
                            >{{ channelName(mark.channel_id) }} ·
                            {{ fmt(mark.start, true) }}</small
                          >
                        </div>
                        <div class="row-actions">
                          <button
                            class="soft-primary"
                            @click="jumpToBookmark(mark)"
                          >
                            定位
                          </button>
                          <ConfirmAction
                            label="移除"
                            title="移除这个时段书签？"
                            message="将永久移除此书签，原始录像仍按现有保留策略保存。"
                            button-class="text-button"
                            :disabled="!!busy"
                            @confirm="
                              act('delete-mark', async () => {
                                await api('bookmarks/' + mark.id, 'DELETE');
                              })
                            "
                          />
                        </div>
                      </div>
                    </div>
                  </div>
                </div>
              </section>
            </aside>
          </div>
        </template>

        <template v-else-if="page === 'libraries'">
          <div class="info-strip">
            <span class="check-circle"><Icon name="check" /></span>
            <div>
              <strong>同一时间轴，不同存储位置</strong>
              <p>
                录像先在本机完成分片，复制并校验后写入目标库。未完成上传的唯一副本会继续保留。
              </p>
            </div>
          </div>
          <section class="library-grid">
            <article
              class="panel library-card"
              v-for="l in data.libraries"
              :key="l.id"
            >
              <div class="section-heading">
                <span class="storage-icon"
                  ><Icon
                    :name="
                      l.type === 's3' || l.type === 'webdav'
                        ? 'cloud'
                        : l.type === 'mount' || l.type === 'smb'
                          ? 'folderNetwork'
                          : 'hardDrive'
                    " /></span
                ><span
                  :class="[
                    'badge',
                    l.state === 'ready'
                      ? 'green'
                      : l.state === 'unavailable'
                        ? 'red'
                        : 'neutral',
                  ]"
                  >{{ label(l.state) }}</span
                >
              </div>
              <h2>
                {{ l.name }}
                <span
                  v-if="l.id === data.settings.default_library"
                  class="badge neutral"
                  >默认</span
                >
              </h2>
              <p class="muted">
                {{ label(l.type) }} · {{ l.writable ? "可写入" : "只读" }}
              </p>
              <code>{{ libraryAddress(l) }}</code>
              <div class="capacity-label">
                <strong>{{ bytes(l.used_bytes) }}</strong
                ><span>{{
                  l.quota_bytes ? "配额 " + bytes(l.quota_bytes) : "未设置配额"
                }}</span>
              </div>
              <div class="capacity-bar">
                <span
                  :style="{
                    width:
                      Math.min(
                        100,
                        l.quota_bytes
                          ? (l.used_bytes / l.quota_bytes) * 100
                          : 0,
                      ) + '%',
                  }"
                ></span>
              </div>
              <div class="library-meta">
                <span
                  >保留
                  {{
                    l.retention_days ? l.retention_days + " 天" : "直至手动处理"
                  }}</span
                ><span>SHA-256 校验</span>
              </div>
              <div class="card-actions">
                <button @click="fileLibrary = l">管理文件</button>
                <button
                  :disabled="!!busy"
                  @click="
                    act('check-' + l.id, async () => {
                      await api('libraries/' + l.id + '/check', 'POST', {});
                      notice = l.writable
                        ? '读写与校验检测通过'
                        : '只读连接检测通过';
                    })
                  "
                >
                  检测连接</button
                ><button @click="newLibrary(l)">编辑</button
                ><button
                  class="text-button"
                  :disabled="!!busy"
                  @click="submitJob('reindex', { target: l.id })"
                >
                  扫描重建索引
                </button>
              </div>
            </article>
            <button class="add-library" @click="newLibrary()">
              <span class="add-library-icon"><Icon name="plus" /></span
              ><strong>添加一个录像库</strong
              ><small>本地 · NAS · SMB · 外置 · S3 · WebDAV</small>
            </button>
          </section>
          <p class="footnote">
            本地目录需要预先创建在允许的存储根目录内。挂载目录与外置存储会检查身份标记，避免误写到其他磁盘。SMB 共享在页面填写服务器与账号，无需预先挂载。WebDAV 使用服务地址与独立录像目录。
          </p>
        </template>

        <template v-else-if="page === 'backups'">
          <section class="panel padded snapshot-callout">
            <span class="storage-icon"><Icon name="archive" /></span>
            <div>
              <h2>把配置与时间轴，也留一份。</h2>
              <p class="muted">
                恢复包包含设备描述、存储库、任务策略和一致性索引快照；授权密钥由本机单独保存。
              </p>
            </div>
            <button :disabled="!!busy" @click="submitJob('snapshot')">
              生成恢复包
            </button>
          </section>
          <div class="section-heading">
            <h2>备份策略</h2>
            <button @click="newBackup()"><Icon name="plus" />新建策略</button>
          </div>
          <section class="panel">
            <div v-if="!data.backup_policies.length" class="empty compact">
              还没有自动备份策略。添加第二个录像库后，可以设置定期复制。
            </div>
            <div
              class="backup-row"
              v-for="b in data.backup_policies"
              :key="b.id"
            >
              <div>
                <strong>{{ b.name }}</strong
                ><small
                  >{{ libraryName(b.source) }} → {{ libraryName(b.target) }} ·
                  每 {{ b.interval_hours }} 小时</small
                ><small>上次调度：{{ fmt(b.last_run, true) }}</small>
              </div>
              <span :class="['badge', b.enabled ? 'green' : 'neutral']">{{
                b.enabled ? "自动运行" : "已暂停"
              }}</span
              ><button
                :disabled="!!busy"
                @click="
                  submitJob('copy', {
                    source: b.source,
                    target: b.target,
                    channel_id: b.channel_id,
                  })
                "
              >
                立即备份</button
              ><button
                :disabled="!!busy"
                @click="
                  act('backup-toggle', async () => {
                    await api('backup-policies/' + b.id, 'PUT', {
                      ...b,
                      enabled: !b.enabled,
                    });
                  })
                "
              >
                {{ b.enabled ? "暂停" : "启用" }}
              </button>
              <ConfirmAction
                label="删除策略"
                :title="'删除备份策略「' + b.name + '」？'"
                message="删除后不再自动调度，已有备份副本与任务记录保留。正在运行的任务可在任务记录中停止。"
                :disabled="!!busy"
                @confirm="
                  act('backup-delete', async () => {
                    await api('backup-policies/' + b.id, 'DELETE');
                    notice = '备份策略已删除';
                  })
                "
              />
            </div>
          </section>
          <div class="pagination">
            <button @click="go('tasks')">查看与管理备份任务</button>
          </div>
        </template>
        <template v-else-if="page === 'tasks'"
          ><TaskHistory
            :jobs="data.jobs"
            :channels="data.channels"
            :libraries="data.libraries"
            @changed="refresh()"
        /></template>

        <template v-else-if="page === 'accounts'"
          ><Accounts
            :user="user"
            :channels="data.channels"
            @changed="refresh()"
        /></template>

        <template v-else-if="page === 'settings'">
          <section class="panel">
            <div class="section-heading padded">
              <div>
                <h2>摄像头与录像</h2>
                <p class="muted">
                  每个镜头独立设置。约
                  {{ data.segment_seconds }} 秒分片，原始音视频不重新编码。
                </p>
              </div>
            </div>
            <div v-if="!data.channels.length" class="empty compact">
              还没有接入摄像头，可在账号管理中导入设备后配置录像策略。
            </div>
            <div class="record-policy" v-for="c in data.channels" :key="c.id">
              <div>
                <div class="policy-title">
                  <strong>{{ c.name }}</strong
                  ><span
                    :class="[
                      'badge',
                      policy(c.id).enabled ? 'green' : 'neutral',
                    ]"
                    >{{ policy(c.id).enabled ? "已启用" : "已暂停" }}</span
                  >
                </div>
                <small>{{ c.model }} · 镜头 {{ c.lens }}</small>
              </div>
              <div class="connection-summary">
                <small>自动匹配连接</small
                ><span>{{
                  connection(c) === "lan" ? "局域网优先 · 中继备用" : "中继连接"
                }}</span>
              </div>
              <label
                >录像库<select
                  :value="policy(c.id).library_id"
                  :disabled="!!busy"
                  @change="
                    savePolicy(c, {
                      library_id: ($event.target as HTMLSelectElement).value,
                    })
                  "
                >
                  <option
                    v-for="l in data.libraries.filter((l: Item) => l.writable)"
                    :value="l.id"
                  >
                    {{ l.name }}
                  </option>
                </select></label
              ><button
                :class="policy(c.id).enabled ? '' : 'primary'"
                :disabled="!!busy"
                @click="savePolicy(c, { enabled: !policy(c.id).enabled })"
              >
                {{ policy(c.id).enabled ? "暂停录像" : "启用录像" }}
              </button>
            </div>
          </section>
          <div class="section-heading">
            <h2>录像健康</h2>
            <span class="muted">状态以媒体进展与已完成分片为依据</span>
          </div>
          <section class="panel">
            <div v-if="!data.channels.length" class="empty compact">
              还没有通道健康记录。
            </div>
            <div v-for="c in data.channels" :key="c.id" class="health-row">
              <div>
                <strong>{{ c.name }}</strong
                ><small>{{ health(c.id).reason }}</small>
              </div>
              <span :class="['badge', badgeTone(health(c.id).state)]">{{
                label(health(c.id).state)
              }}</span>
              <div>
                <small>最后媒体进展</small>{{ fmt(health(c.id).last_media) }}
              </div>
              <div>
                <small>最后完成分片</small>{{ fmt(health(c.id).last_segment) }}
              </div>
              <div>
                <small>抽样解码</small
                >{{
                  health(c.id).decode_result
                    ? label(health(c.id).decode_result)
                    : "尚未检查"
                }}
              </div>
            </div>
          </section>
          <div class="two-column">
            <section class="panel padded">
              <h2>告警与静默</h2>
              <p class="muted">
                同类异常合并显示；确认处理与异常恢复分别记录。静默期间告警照常保留，通知稍后显示。
              </p>
              <form
                class="settings-form"
                @submit.prevent="
                  act('settings', async () => {
                    await api('settings', 'PUT', settings);
                    notice = '设置已保存';
                  })
                "
              >
                <label
                  >默认录像库<select v-model="settings.default_library">
                    <option v-for="l in data.libraries" :value="l.id">
                      {{ l.name }}
                    </option>
                  </select></label
                >
                <div class="field-pair">
                  <label
                    >静默开始<input
                      type="time"
                      v-model="settings.quiet_start" /></label
                  ><label
                    >静默结束<input type="time" v-model="settings.quiet_end"
                  /></label>
                </div>
                <label
                  >时区<input
                    v-model="settings.timezone"
                    placeholder="Asia/Shanghai" /></label
                ><label class="checkbox-label"
                  ><input
                    type="checkbox"
                    v-model="settings.recovery_notifications"
                  />显示异常恢复通知</label
                ><button class="primary" :disabled="!!busy">保存设置</button>
              </form>
            </section>
            <section class="panel padded">
              <h2>配置与索引恢复</h2>
              <p class="muted">
                先查看恢复预览，再应用。应用前自动保存回滚点，恢复的录像和备份策略会保持暂停。
              </p>
              <div class="recovery-actions">
                <button :disabled="!!busy" @click="submitJob('snapshot')">
                  生成恢复包</button
                ><button :disabled="!!busy" @click="fileInput?.click()">
                  选择恢复包</button
                ><input
                  ref="fileInput"
                  type="file"
                  accept=".zip"
                  class="visually-hidden"
                  @change="previewRecovery"
                />
              </div>
              <div v-if="recovery" class="recovery-preview">
                <h3>恢复预览</h3>
                <p>{{ fmt(recovery.created, true) }}</p>
                <strong
                  >{{ recovery.channels }} 个通道 ·
                  {{ recovery.libraries }} 个录像库 ·
                  {{ recovery.segments }} 个分片</strong
                >
                <ul>
                  <li v-for="warning in recovery.warnings">{{ warning }}</li>
                </ul>
                <details>
                  <summary>查看将恢复的设备和录像库</summary>
                  <p v-for="c in recovery.channel_details" :key="c.id">
                    {{ c.name }} · {{ c.model
                    }}<span
                      v-for="source in c.sources"
                      :key="source.name"
                      class="muted"
                    >
                      / {{ source.name }}：{{ source.host }}</span
                    >
                  </p>
                  <p v-for="l in recovery.library_details" :key="l.id">
                    {{ l.name }} ·
                    {{ libraryAddress(l) }}
                  </p>
                </details>
                <div class="recovery-preview-actions">
                  <button
                    class="primary"
                    :disabled="!!busy"
                    @click="applyRecovery(recovery.id)"
                  >
                    应用此恢复包</button
                  ><button @click="recovery = undefined">取消</button>
                </div>
              </div>
              <div v-if="rollbackID" class="message success">
                已保留应用前的回滚点。<button
                  :disabled="!!busy"
                  @click="applyRecovery(rollbackID)"
                >
                  恢复到上一状态
                </button>
              </div>
            </section>
          </div>
          <CacheManager
            @changed="
              recovery = undefined;
              rollbackID = '';
              refresh();
            "
          />
        </template>
        <template v-else-if="page === 'me'">
          <section class="panel padded me-summary-panel">
            <h2>本机服务与访问状态</h2>
            <p class="muted">
              当前访问地址
              {{ serverHost }}，所有实时观看与回放均通过本机自动匹配连接。
            </p>
            <div class="me-status-grid">
              <div class="me-status-item">
                <small>服务状态</small>
                <strong>{{
                  connected ? "本地引擎运行中" : "正在重连本地服务"
                }}</strong>
              </div>
              <div class="me-status-item">
                <small>已授权通道</small>
                <strong>{{ data.channels.length }} 路摄像头</strong>
              </div>
            </div>
          </section>
        </template>
        <div
          v-if="isMeGroup"
          :class="[
            'mobile-me-logout',
            { 'me-standalone-logout': page === 'me' },
          ]"
        >
          <button class="danger logout-full-button" @click="$emit('logout')">
            <Icon name="logout" />退出本机登录
          </button>
          <p class="mobile-me-foot">见家 · 留下影像，也留住安心。</p>
        </div>
        <footer class="desktop-footer">
          见家 <span>·</span> 留下影像，也留住安心。<span class="push"
            >小米摄像头 · 本地管理</span
          >
        </footer>
      </div>
    </main>

    <nav class="mobile-bottom-nav" aria-label="手机底部导航">
      <button
        v-for="t in mobileTabs"
        :key="t.id"
        :class="{ selected: t.active }"
        :aria-current="t.active ? 'page' : undefined"
        @click="go(t.target)"
      >
        <span class="bottom-nav-icon">
          <Icon :name="t.icon" />
          <span v-if="t.badge" :class="['bottom-nav-badge', t.tone]">{{
            t.badge > 99 ? "99+" : t.badge
          }}</span>
        </span>
        <span class="bottom-nav-label">{{ t.label }}</span>
      </button>
    </nav>

    <LibraryFiles
      v-if="fileLibrary"
      :library="fileLibrary"
      :channels="data.channels"
      @close="fileLibrary = undefined"
      @changed="refresh()"
    />
    <div class="overlay" v-if="modal" @click.self="modal = ''">
      <section
        class="dialog"
        role="dialog"
        aria-modal="true"
        :aria-label="modal === 'library' ? '录像库配置' : '备份策略'"
      >
        <div class="section-heading">
          <h2>
            {{
              modal === "library"
                ? form.id
                  ? "编辑录像库"
                  : "添加录像库"
                : "新建备份策略"
            }}
          </h2>
          <button
            class="icon-button"
            @click="modal = ''"
            aria-label="关闭对话框"
          >
            <Icon name="close" />
          </button>
        </div>
        <form
          v-if="modal === 'library'"
          @submit.prevent="saveLibrary()"
          class="settings-form"
        >
          <label
            >名称<input
              v-model="form.name"
              required
              maxlength="100"
              placeholder="例如：日常录像库" /></label
          ><label
            >存储类型<select v-model="form.type">
              <option value="local">本地目录</option>
              <option value="mount">NAS 挂载目录</option>
              <option value="smb">SMB 共享</option>
              <option value="external">外置存储</option>
              <option value="s3">S3 兼容对象存储</option>
              <option value="webdav">WebDAV</option>
            </select></label
          ><label v-if="!['s3', 'webdav', 'smb'].includes(form.type)"
            >目录<input
              v-model="form.path"
              placeholder="/绝对路径/录像目录"
              required /></label
          ><template v-else
            ><label
              >服务地址<input
                v-model="form.endpoint"
                :placeholder="form.type === 'smb' ? '192.168.31.14 或 nas.example.com:445' : form.type === 'webdav' ? 'https://dav.example.com/remote.php/dav/files/用户名' : 'https://s3.example.com'"
                required
            /></label>
            <div v-if="form.type === 'smb'" class="field-pair">
              <label>共享名<input v-model="form.share" placeholder="例如：recordings" required maxlength="255" /></label>
              <label>域（可选）<input v-model="form.domain" placeholder="WORKGROUP 或公司域" maxlength="255" /></label>
            </div>
            <div v-if="form.type === 's3'" class="field-pair">
              <label>存储桶<input v-model="form.bucket" required /></label
              ><label
                >区域<input v-model="form.region" placeholder="us-east-1"
              /></label>
            </div>
            <label
              >{{ form.type === 's3' ? '对象前缀' : '录像目录' }}<input
                v-model="form.prefix"
                placeholder="留空会自动分配独立前缀" /></label
            ><template v-if="form.type === 'webdav'">
              <label>写入方式<select v-model="form.webdav_write_mode"><option value="atomic">标准写入（上传后改名）</option><option value="direct">兼容直写（OpenList 等服务）</option></select><small>兼容直写跳过远端改名，回读校验通过后才登记录像。读取支持安全跟随 302 直链；直链不可用时可使用 OpenList 本机代理。</small></label>
            </template>
            <template v-if="form.type === 'webdav' || form.type === 'smb'">
              <label>用户名<input v-model="form.username" autocomplete="off" required maxlength="1024" /></label>
              <label>密码<input v-model="form.password" type="password" autocomplete="new-password" :required="!form.id" :placeholder="form.id ? '留空保留已保存的密码' : form.type === 'smb' ? 'SMB 账号密码' : 'WebDAV 密码或应用专用密码'" maxlength="8192" /></label>
            </template>
            <template v-else>
              <label>Access Key<input v-model="form.access_key" autocomplete="off" required maxlength="1024" /></label>
              <label>Secret Key<input v-model="form.secret_key" type="password" autocomplete="new-password" :required="!form.id" :placeholder="form.id ? '留空保留已保存的密钥' : 'S3 访问密钥'" maxlength="8192" /></label>
              <label>会话令牌（可选）<input v-model="form.session_token" type="password" autocomplete="new-password" :placeholder="form.has_session_token ? '已保存；留空保留原值' : '临时凭据使用的 Session Token'" maxlength="32768" /></label>
              <label v-if="form.has_session_token" class="checkbox-label"><input type="checkbox" v-model="form.clear_session_token" />移除已保存的会话令牌</label>
            </template>
            <small>密码与密钥保存在本机，不会包含在配置恢复包中。</small>
            <label v-if="form.type === 's3'" class="checkbox-label"
              ><input
                type="checkbox"
                v-model="form.path_style"
              />使用路径格式访问存储桶</label
            ></template
          >
          <div class="field-pair">
            <label
              >容量配额 / GB<input
                type="number"
                min="0"
                step="0.1"
                v-model.number="form.quota_gb"
              /><small>0 表示不限制；空间或配额不足时自动清理最早一天的录像</small></label
            ><label
              >保留天数<input
                type="number"
                min="0"
                v-model.number="form.retention_days"
              /><small>0 表示不自动清理</small></label
            >
          </div>
          <label class="checkbox-label"
            ><input
              type="checkbox"
              v-model="form.writable"
            />允许写入与按策略清理</label
          >
          <div class="dialog-actions">
            <button type="button" @click="modal = ''">取消</button
            ><button class="primary" :disabled="!!busy">
              {{ busy === "library" ? "正在保存…" : "保存录像库" }}
            </button>
          </div>
        </form>
        <form v-else @submit.prevent="saveBackup()" class="settings-form">
          <label>策略名称<input v-model="form.name" required /></label
          ><label
            >来源录像库<select v-model="form.source" required>
              <option v-for="l in data.libraries" :value="l.id">
                {{ l.name }}
              </option>
            </select></label
          ><label
            >目标录像库<select v-model="form.target" required>
              <option value="" disabled>选择另一录像库</option>
              <option
                v-for="l in data.libraries.filter(
                  (l: Item) => l.id !== form.source && l.writable,
                )"
                :value="l.id"
              >
                {{ l.name }}
              </option>
            </select></label
          ><label
            >摄像头<select v-model="form.channel_id">
              <option value="">全部摄像头</option>
              <option v-for="c in data.channels" :value="c.id">
                {{ c.name }}
              </option>
            </select></label
          ><label
            >运行间隔 / 小时<input
              type="number"
              min="1"
              max="168"
              v-model.number="form.interval_hours"
              required /></label
          ><label class="checkbox-label"
            ><input
              type="checkbox"
              v-model="form.enabled"
            />保存后启用自动备份</label
          >
          <div class="dialog-actions">
            <button type="button" @click="modal = ''">取消</button
            ><button class="primary" :disabled="!!busy">保存策略</button>
          </div>
        </form>
        <p v-if="error" class="error-text" role="alert">{{ error }}</p>
      </section>
    </div>

    <div
      v-if="alertOpen"
      class="drawer-overlay"
      @click.self="alertOpen = false"
    >
      <aside
        class="alert-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="告警中心"
      >
        <div class="section-heading">
          <div>
            <h2>
              告警中心
              <span class="badge red" v-if="activeAlerts.length">{{
                activeAlerts.length
              }}</span>
            </h2>
            <p class="muted">发现异常，也记录恢复。</p>
          </div>
          <button
            class="icon-button"
            aria-label="关闭告警中心"
            @click="alertOpen = false"
          >
            <Icon name="close" />
          </button>
        </div>
        <div v-if="isAdmin" class="alert-cleanup-actions">
          <ConfirmAction
            label="清理已恢复"
            title="清理已恢复的告警？"
            message="将永久清除所有已恢复的告警及关联通知，正在发生的异常和其他提示会保留。"
            :disabled="!!busy || !recoveredAlerts.length"
            @confirm="clearAlertRecords('alerts?state=recovered')"
          />
          <ConfirmAction
            label="清空告警"
            title="清空全部告警记录？"
            message="将永久清除所有告警及通知记录，包括正在发生的异常记录。检测会继续，仍未恢复的异常将在后续检测中重新告警。"
            :disabled="!!busy || !data.alerts.length"
            @confirm="clearAlertRecords('alerts')"
          />
        </div>
        <p v-if="notice" class="message success" role="status">{{ notice }}</p>
        <p v-if="error" class="message error" role="alert">{{ error }}</p>
        <label class="checkbox-label"
          ><input
            type="checkbox"
            v-model="showRecovered"
          />显示已恢复的记录（{{ recoveredAlerts.length }}）</label
        >
        <div v-if="!visibleAlerts.length" class="empty">
          <span class="check-circle"><Icon name="check" /></span
          >目前没有待处理的告警
        </div>
        <article v-for="a in visibleAlerts" :key="a.id" class="alert-item">
          <div class="section-heading">
            <span :class="['badge', a.state === 'active' ? 'red' : 'green']">{{
              label(a.state)
            }}</span
            ><small>{{ fmt(a.last, true) }}</small>
          </div>
          <h3>{{ a.message }}</h3>
          <p class="muted">
            {{ channelName(a.scope) }} · 合并 {{ a.count }} 次
          </p>
          <p v-if="a.acknowledged" class="muted">
            已确认处理{{ a.state === "active" ? "，等待实际恢复" : "" }}
          </p>
          <p v-if="a.silenced_until" class="muted">
            静默至 {{ fmt(a.silenced_until, true) }}
          </p>
          <div class="card-actions">
            <button
              v-if="!a.acknowledged"
              :disabled="!!busy"
              @click="
                act('ack', async () => {
                  await api('alerts/' + a.id, 'PUT', { acknowledged: true });
                })
              "
            >
              确认处理</button
            ><button
              v-if="a.state === 'active'"
              :disabled="!!busy"
              @click="
                act('silence', async () => {
                  await api('alerts/' + a.id, 'PUT', { silence_minutes: 60 });
                })
              "
            >
              静默 1 小时
            </button>
            <ConfirmAction
              v-if="isAdmin"
              label="清除记录"
              title="清除这条告警？"
              :message="a.state === 'active'
                ? '将永久清除这条告警及关联通知。异常仍未恢复时，会在后续检测中重新告警。'
                : '将永久清除这条告警及关联通知。'"
              :disabled="!!busy"
              @confirm="clearAlertRecords('alerts/' + a.id)"
            />
          </div>
        </article>
        <div class="section-heading alert-notifications-heading">
          <h3>最近通知</h3>
          <ConfirmAction
            v-if="isAdmin"
            label="清空通知"
            title="清空全部通知记录？"
            message="将永久清除所有通知，包括静默期间暂缓显示的通知。告警记录会保留，后续的新通知正常产生。"
            :disabled="!!busy || !data.notifications.length"
            @confirm="clearAlertRecords('notifications')"
          />
        </div>
        <div
          v-for="n in visibleNotifications"
          :key="n.id"
          class="list-row"
        >
          <div>
            <strong
              >{{ n.kind === "recovery" ? "已恢复：" : ""
              }}{{ n.message }}</strong
            ><small
              >{{ fmt(n.created, true) }} ·
              {{ n.state === "read" ? "已读" : "未读" }}</small
            >
          </div>
          <button
            v-if="n.state === 'ready'"
            class="text-button"
            :disabled="!!busy"
            @click="
              act('read-note', async () => {
                await api('notifications/' + n.id, 'PUT', {});
              })
            "
          >
            标为已读
          </button>
        </div>
        <p v-if="!visibleNotifications.length" class="muted">暂无可显示的通知</p>
        <p class="footnote">确认处理和清除记录不会将异常标记为恢复，仍未恢复的异常会重新告警。</p>
      </aside>
    </div>
  </div>
</template>
