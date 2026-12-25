import { createApp } from "vue";
import { createPinia } from "pinia";
import App from "./App.vue";
import router from "./router";
import { DialogPlugin, LoadingPlugin, MessagePlugin, NotifyPlugin } from "tdesign-vue-next";
// 引入组件库的少量全局样式变量
import "tdesign-vue-next/dist/tdesign.css";
import "@/assets/theme/theme.css";
import "@/assets/theme/tdesign-overrides.less";
import "@/assets/dropdown-menu.less";
import "@/components/css/chat-hljs-theme.less";
import "@/components/css/assistant-page-fill.less";
// vue-virtual-scroller ships its own tiny stylesheet — required for
// RecycleScroller/DynamicScroller to size their viewport correctly.
// Without it the scroller computes 0 height and renders no items.
import "vue-virtual-scroller/dist/vue-virtual-scroller.css";
import i18n, { initI18n } from "./i18n";
import { initTheme } from "@/composables/useTheme";
import { initFont } from "@/composables/useFont";
import { installTDesignIconOfflineGuard } from "@/utils/tdesign-icon-offline";
import { installAutofillGuard } from "@/utils/disable-autofill";
import { loadRuntimeBranding } from "@/config/brand";
import { useAuthStore } from "@/stores/auth";
import { getAccessToken, migrateLegacyStorageKeys } from "@/utils/storageKeys";
import { trySilentRefresh } from "@/utils/authRefresh";

// 必须在 Vue 组件挂载之前执行，避免 tdesign-icons 运行时请求 tdesign.gtimg.com
installTDesignIconOfflineGuard();
// 将历史 weknora_* / WeKnora_* 键平滑迁移到 infohub_*（零强制登出）
migrateLegacyStorageKeys();

initTheme();
initFont();

async function bootstrap() {
  const app = createApp(App);

  // 全局错误处理：捕获未处理的组件错误，防止白屏
  app.config.errorHandler = (err, instance, info) => {
    console.error("[InfoHub] Unhandled Vue error:", err, "\nComponent:", instance, "\nInfo:", info);
  };

  // TDesign 组件由 unplugin-vue-components 按需自动引入，此处仅注册命令式插件。
  app.use(LoadingPlugin);
  app.use(DialogPlugin);
  app.use(MessagePlugin);
  app.use(NotifyPlugin);
  const pinia = createPinia();
  app.use(pinia);

  try {
    await initI18n();
  } catch (err) {
    console.error("[InfoHub] Failed to load initial locale bundle:", err);
  }

  // 拉取运行时白标品牌（不阻塞失败，超时 3s 自动回退默认品牌）
  void loadRuntimeBranding();

  // Capabilities (can_create_tenant, auto_accept_invitation) are not cached
  // in localStorage — reconcile once before first paint when a session exists.
  const authStore = useAuthStore();
  const isAuthPage =
    typeof window !== "undefined" &&
    (window.location.pathname === "/login" || window.location.pathname === "/register");
  if (!getAccessToken() && !isAuthPage) {
    const refreshed = await trySilentRefresh();
    if (refreshed) {
      authStore.setToken(refreshed);
    }
  }
  if (getAccessToken()) {
    try {
      await authStore.refreshFromAuthMe();
    } catch {
      // best-effort; capabilities stay at defaults until the next refresh
    }
  }

  app.use(router);
  app.use(i18n);

  // 等首屏路由（含导航守卫、Lite 自动登录）完成后再挂载，避免先闪默认页再跳转
  await router.isReady();
  app.mount("#app");
  installAutofillGuard();
}

bootstrap();
