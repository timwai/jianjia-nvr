import { createApp } from "vue";
import App from "./Root.vue";
import "./theme.css";
import "./style.css";
import { applyTheme, initPWA } from "./pwa";

try {
  applyTheme(
    localStorage.getItem("jianjia-theme") ||
      (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"),
  );
} catch {
  applyTheme("light");
}
initPWA();
createApp(App).mount("#app");
