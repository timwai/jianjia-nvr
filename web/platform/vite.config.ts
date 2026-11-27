import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  base: "./",
  plugins: [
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
