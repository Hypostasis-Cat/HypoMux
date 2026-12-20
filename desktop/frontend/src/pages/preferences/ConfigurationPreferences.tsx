import { Button } from "@fluentui/react-components";
import { FolderOpen20Regular } from "@fluentui/react-icons";
import { desktopPlatform } from "../../platform/desktop";
import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow } from "./Fields";

export function ConfigurationPreferences({ configuration }: Pick<Preferences, "configuration">) {
  const {
    configPath, saving, migration, setMigrationDialog, setMigrationDialogOpen, text, t,
  } = configuration;

  return (
    <>
      <SettingGroup title={text("配置管理", "Configuration management")}>
        <SettingRow title={t("settings_config_path")} description={configPath || text("正在读取配置文件位置…", "Reading configuration path…")}>
          <Button
            icon={<FolderOpen20Regular />}
            disabled={!configPath}
            onClick={() => desktopPlatform.openDirectory(configPath.replace(/[\\/][^\\/]+$/, ""))}
          >
            {text("打开目录", "Open folder")}
          </Button>
        </SettingRow>
        <SettingRow
          title={text("旧版配置迁移与回滚", "Legacy configuration migration and rollback")}
          description={migration?.message || text("未检测到 HypoMux v2.x 配置", "No HypoMux v2.x configuration was found")}
        >
          <div className="migration-actions">
            <Button
              disabled={!migration?.legacy_found || saving}
              onClick={() => {
                setMigrationDialog("migrate");
                setMigrationDialogOpen(true);
              }}
            >
              {text("迁移旧版配置", "Migrate legacy settings")}
            </Button>
            <Button
              appearance="subtle"
              disabled={!migration?.applied || saving}
              onClick={() => {
                setMigrationDialog("rollback");
                setMigrationDialogOpen(true);
              }}
            >
              {text("回滚", "Rollback")}
            </Button>
          </div>
        </SettingRow>
      </SettingGroup>
    </>
  );
}
