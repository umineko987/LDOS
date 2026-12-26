<script lang="ts">
  import LicenseDialog from "#lib/components/model-install/license-dialog.svelte";
  import { useModelInstaller } from "#lib/components/model-install/installer.svelte.ts";
  import { useBindings } from "#lib/keys/bindings.svelte.ts";
  import { m } from "#lib/paraglide/messages.js";
  import { prefs } from "#lib/prefs/prefs.svelte.ts";

  // 全局可用，但选择安装前不拉取模型表，仍由安装器处理许可。
  const installer = useModelInstaller({ load: false });

  const preferences = () => `${m.nav_settings()} › ${m.nav_settings_preferences()}`;
  useBindings("global", () => [
    {
      id: "settings.models.install-missing",
      label: m.models_install_all,
      group: () => `${m.nav_settings()} › ${m.nav_settings_models()}`,
      palette: true,
      keywords: ["settings", "设置", "models", "install", "missing", "安装缺失模型", "moxing", "anzhuang"],
      run: () => void installer.installMissing(),
    },
    {
      id: "settings.prefs.motion",
      label: () => (prefs.reducedMotion ? m.prefs_command_motion_off() : m.prefs_command_motion_on()),
      group: preferences,
      palette: true,
      keywords: ["settings", "preferences", "设置", "偏好", "reduced motion", "animation", "减少动效", "动画", "dongxiao"],
      run: () => prefs.setMotion(prefs.reducedMotion ? "off" : "on"),
    },
    {
      id: "settings.prefs.density",
      label: () => (prefs.density === "compact" ? m.prefs_command_comfortable() : m.prefs_command_compact()),
      group: preferences,
      palette: true,
      keywords: ["settings", "preferences", "设置", "偏好", "density", "compact", "comfortable", "密度", "紧凑", "舒适", "midu"],
      run: () => prefs.setDensity(prefs.density === "compact" ? "comfortable" : "compact"),
    },
  ]);
</script>

<LicenseDialog {installer} />
