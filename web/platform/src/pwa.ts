import { ref } from "vue";

interface BeforeInstallPromptEvent extends Event {
  prompt(): Promise<void>;
  userChoice: Promise<{ outcome: "accepted" | "dismissed" }>;
}

export const themeState = ref<string>(
  typeof document !== "undefined"
    ? document.documentElement.dataset.theme || "light"
    : "light",
);
export const isStandalone = ref(false);
export const canInstall = ref(false);
export const isIosSafari = ref(false);
export const isOnline = ref(
  typeof navigator !== "undefined" ? navigator.onLine : true,
);
export const installDismissed = ref(false);
export const supportsOfflineShell =
  typeof window !== "undefined" &&
  window.isSecureContext &&
  "serviceWorker" in navigator;

let deferredPrompt: BeforeInstallPromptEvent | null = null;
let initialized = false;

export function applyTheme(value: string) {
  const next = value === "dark" ? "dark" : "light";
  themeState.value = next;
  document.documentElement.dataset.theme = next;
  try {
    localStorage.setItem("jianjia-theme", next);
  } catch {}
  const color = next === "dark" ? "#0e1411" : "#f3f6f4";
  let meta = document.querySelector<HTMLMetaElement>(
    'meta[name="theme-color"]',
  );
  if (!meta) {
    meta = document.createElement("meta");
    meta.name = "theme-color";
    document.head.appendChild(meta);
  }
  meta.content = color;

  const statusMeta = document.querySelector<HTMLMetaElement>(
    'meta[name="apple-mobile-web-app-status-bar-style"]',
  );
  if (statusMeta) {
    statusMeta.content = next === "dark" ? "black-translucent" : "default";
  }
}

export function toggleTheme() {
  applyTheme(themeState.value === "light" ? "dark" : "light");
}

export async function installApp(): Promise<boolean> {
  if (!deferredPrompt) return false;
  const prompt = deferredPrompt;
  deferredPrompt = null;
  canInstall.value = false;
  await prompt.prompt();
  const choice = await prompt.userChoice;
  return choice.outcome === "accepted";
}

export function dismissInstallBanner() {
  installDismissed.value = true;
  try {
    sessionStorage.setItem("jianjia-pwa-dismissed", "1");
  } catch {}
}

export function initPWA() {
  if (initialized || typeof window === "undefined") return;
  initialized = true;

  try {
    installDismissed.value =
      sessionStorage.getItem("jianjia-pwa-dismissed") === "1";
  } catch {}

  const updateStandalone = () => {
    isStandalone.value =
      window.matchMedia("(display-mode: standalone)").matches ||
      (window.navigator as { standalone?: boolean }).standalone === true;
  };
  updateStandalone();
  const mq = window.matchMedia("(display-mode: standalone)");
  mq.addEventListener?.("change", updateStandalone);

  const ua = navigator.userAgent;
  isIosSafari.value =
    (/iP(hone|ad|od)/.test(ua) ||
      (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1)) &&
    /Safari/.test(ua) &&
    !/CriOS|FxiOS|EdgiOS/.test(ua);

  window.addEventListener("beforeinstallprompt", (event) => {
    event.preventDefault();
    deferredPrompt = event as BeforeInstallPromptEvent;
    canInstall.value = true;
  });

  window.addEventListener("appinstalled", () => {
    deferredPrompt = null;
    canInstall.value = false;
    isStandalone.value = true;
  });

  window.addEventListener("online", () => {
    isOnline.value = true;
  });
  window.addEventListener("offline", () => {
    isOnline.value = false;
  });

  if (supportsOfflineShell) {
    const register = () => {
      navigator.serviceWorker.register("./sw.js", { scope: "./" }).catch(() => {
        // The online interface remains usable if the browser disables workers.
      });
    };
    if (document.readyState === "complete") register();
    else window.addEventListener("load", register, { once: true });
  }
}
