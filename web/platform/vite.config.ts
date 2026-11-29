import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
import { readFileSync } from "node:fs";
import { pwaBuild } from "./pwa-build.mjs";

export default defineConfig({
  base: "./",
  plugins: [
    pwaBuild(),
    {
      name: "hls-license",
      generateBundle() {
        this.emitFile({
          type: "asset",
          fileName: "licenses/hls.js.txt",
          source: readFileSync(
            new URL("./node_modules/hls.js/LICENSE", import.meta.url),
            "utf8",
          ),
        });
      },
    },
    vue({
      template: {
        compilerOptions: { isCustomElement: (tag) => tag === "video-stream" },
      },
    }),
  ],
  build: { outDir: "../../internal/platform/ui", emptyOutDir: true },
  server: {
    proxy: {
      "/api": "http://127.0.0.1:11984",
      "/video-stream.js": "http://127.0.0.1:11984",
      "/video-rtc.js": "http://127.0.0.1:11984",
    },
  },
});
