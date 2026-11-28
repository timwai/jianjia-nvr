import { createApp } from "vue";
import App from "./Root.vue";
import "./theme.css";
import "./style.css";
try {
  document.documentElement.dataset.theme =
    localStorage.getItem("jianjia-theme") ||
    (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
} catch {
  document.documentElement.dataset.theme = "light";
}
createApp(App).mount("#app");
