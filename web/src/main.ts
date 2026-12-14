import { message } from "antdv-next";
import { createApp, watch } from "vue";
import App from "./App.vue";
import { store } from "./store";
import "./codeHighlighter";
import "@antdv-next/x-markdown/themes/index.css";
import "@antdv-next/x-markdown/themes/light.css";
import "@antdv-next/x-markdown/themes/dark.css";
import "./styles/tokens.css";
import "./styles/base.css";
import "./styles/overrides.css";
import "virtual:uno.css";

// Collapse bursts of toasts into a layered stack (latest on top) instead of a tall column.
message.config({ stack: { threshold: 2 } });

watch(
  () => store.settings?.theme,
  (t) => t && localStorage.setItem("x-chat.theme", JSON.stringify(t)),
);

createApp(App).mount("#app");
