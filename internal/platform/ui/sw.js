// Replaced with deterministic build contents by pwa-build.mjs.
const REVISION = "ffef5c14d3c7e729ef45";
const FILES = ["assets/hls.light-COQA7L2n.js","assets/index-3emKLxib.css","assets/index-B3fgT6f-.js","icons/apple-touch-icon.png","icons/icon-192.png","icons/icon-512.png","icons/icon-maskable-512.png","icons/icon.svg","index.html","manifest.webmanifest"];
const SCOPE = new URL(self.registration.scope);
const CACHE_PREFIX = `jianjia-nvr-shell:${encodeURIComponent(SCOPE.pathname)}:`;
const CACHE_NAME = CACHE_PREFIX + REVISION;
// Go's FileServer redirects index.html to ./; cache the canonical, unredirected HTML.
const SHELL = SCOPE.href;
const INDEX_PATH = new URL("index.html", SCOPE).pathname;
const PRECACHE_URLS = FILES.map((file) =>
  file === "index.html" ? SHELL : new URL(file, SCOPE).href,
);
const STATIC_URLS = new Set(PRECACHE_URLS);

self.addEventListener("install", (event) => {
  event.waitUntil(
    (async () => {
      try {
        const cache = await caches.open(CACHE_NAME);
        await cache.addAll(PRECACHE_URLS);
      } catch (error) {
        await caches.delete(CACHE_NAME);
        throw error;
      }
      // Updates wait for existing tabs to close so their lazy chunks stay available.
    })(),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    (async () => {
      const keys = await caches.keys();
      await Promise.all(
        keys
          .filter((key) => key.startsWith(CACHE_PREFIX) && key !== CACHE_NAME)
          .map((key) => caches.delete(key)),
      );
      await self.clients.claim();
    })(),
  );
});

self.addEventListener("fetch", (event) => {
  const request = event.request;
  const url = new URL(request.url);
  const path = url.pathname;
  // Only the public shell is cached. Accounts, API responses and media bypass it.
  if (
    request.method !== "GET" ||
    url.origin !== SCOPE.origin ||
    path.includes("/api/")
  )
    return;
  if (
    request.mode === "navigate" &&
    (path === SCOPE.pathname || path === INDEX_PATH)
  ) {
    event.respondWith(
      (async () => {
        try {
          return await fetch(request);
        } catch {
          const cache = await caches.open(CACHE_NAME);
          return (await cache.match(SHELL)) || Response.error();
        }
      })(),
    );
  } else if (STATIC_URLS.has(url.href) && url.href !== SHELL) {
    event.respondWith(
      (async () => {
        const cache = await caches.open(CACHE_NAME);
        return (await cache.match(request)) || fetch(request);
      })(),
    );
  }
});
