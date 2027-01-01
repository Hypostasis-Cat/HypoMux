import { Button } from "@heroui/react";
import { FolderOpen } from "lucide-react";
import { ServiceMessage } from "../../components/ui/ServiceMessage";
import { desktopPlatform } from "../../platform/desktop";
import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow } from "./Fields";

export function ConfigurationPreferences({ configuration }: Pick<Preferences, "configuration">) {
  const {
    configPath, migrationDisabled, networkDirty, migration, setMigrationDialog, setMigrationDialogOpen, text, t,
  } = configuration;

  return (
    <>
      <SettingGroup title={text("配置管理", "Configuration management")}>
        <SettingRow title={t("settings_config_path")} copyable={!!configPath} description={configPath || text("正在读取配置文件位置…", "Reading configuration path…")}>
          <Button
            isDisabled={!configPath}
            onPress={() => desktopPlatform.openDirectory(configPath.replace(/[\\/][^\\/]+$/, ""))}
            variant="secondary"
            size="sm"><FolderOpen size={17} />
            {text("打开目录", "Open folder")}
          </Button>
        </SettingRow>
        <SettingRow
          title={text("旧版配置迁移与回滚", "Legacy configuration migration and rollback")}
          description={networkDirty && (migration?.legacy_found || migration?.applied)
            ? text("请先保存端口与 DNS 的更改，再迁移或回滚。", "Save port and DNS changes before migrating or rolling back.")
            : migration?.message ? <ServiceMessage message={migration.message}
              fallback={migration.applied ? "Legacy settings were imported. You can roll back to your previous settings."
                : migration.legacy_found ? "A HypoMux v2.x profile is available to import." : "Review the previous migration."} />
            : text("未检测到 HypoMux v2.x 配置", "No HypoMux v2.x configuration was found")}
        >
          <div className="migration-actions">
            <Button
              isDisabled={!migration?.legacy_found || migrationDisabled}
              onPress={() => {
                setMigrationDialog("migrate");
                setMigrationDialogOpen(true);
              }}
              variant="secondary"
              size="sm">
              {text("迁移旧版配置", "Migrate legacy settings")}
            </Button>
            <Button
              isDisabled={!migration?.applied || migrationDisabled}
              onPress={() => {
                setMigrationDialog("rollback");
                setMigrationDialogOpen(true);
              }}
              variant="ghost"
              size="sm">
              {text("回滚", "Rollback")}
            </Button>
          </div>
        </SettingRow>
      </SettingGroup>
    </>
  );
}
