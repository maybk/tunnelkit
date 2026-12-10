<script setup lang="ts">
import { computed, defineAsyncComponent, ref, watch } from 'vue'
import AppSwitch from '@/components/base/AppSwitch.vue'
import AppButton from '@/components/base/button/AppButton.vue'
import SettingCard from '@/components/settings/SettingCard.vue'
import SettingRow from '@/components/settings/SettingRow.vue'
import { useBackupStore } from '@/stores/useBackupStore'
import { useSettingsStore } from '@/stores/useSettingsStore'

const BackupExportDialog = defineAsyncComponent(
  () => import('@/components/settings/BackupExportDialog.vue'),
)
const BackupImportDialog = defineAsyncComponent(
  () => import('@/components/settings/BackupImportDialog.vue'),
)

const settingsStore = useSettingsStore()
const backupStore = useBackupStore()

const exportDialogMounted = ref(false)
const importDialogMounted = ref(false)

const isBackupBusy = computed(() => backupStore.exportBusy || backupStore.importTriggerBusy)

watch(
  () => backupStore.exportDialogOpen,
  (open) => {
    if (open) exportDialogMounted.value = true
  },
  { immediate: true },
)

watch(
  () => backupStore.importDialogOpen,
  (open) => {
    if (open) importDialogMounted.value = true
  },
  { immediate: true },
)
</script>

<template>
  <div class="space-y-5">
    <SettingCard title="更新">
      <SettingRow label="自动检查更新" description="启动应用后自动在后台检查新版本">
        <AppSwitch
          data-testid="auto-check-update-switch"
          :model-value="settingsStore.settings.autoCheckUpdate"
          aria-label="自动检查更新"
          @update:model-value="settingsStore.saveSettings({ autoCheckUpdate: $event })"
        />
      </SettingRow>
    </SettingCard>

    <SettingCard title="数据">
      <SettingRow label="配置备份" description="导出或导入连接配置与设置，可选包含加密密码">
        <div class="flex items-center gap-2">
          <AppButton
            type="button"
            variant="outline"
            size="sm"
            data-testid="backup-import-trigger"
            :aria-busy="backupStore.inspecting || backupStore.importing"
            :disabled="isBackupBusy || Boolean(backupStore.updateBlockedReason)"
            @click="backupStore.pickAndInspectBackup()"
          >
            导入
          </AppButton>
          <AppButton
            type="button"
            variant="outline"
            size="sm"
            data-testid="backup-export-trigger"
            :aria-busy="backupStore.exporting"
            :disabled="isBackupBusy"
            @click="backupStore.openExportDialog()"
          >
            导出
          </AppButton>
        </div>
      </SettingRow>
    </SettingCard>

    <BackupExportDialog
      v-if="exportDialogMounted"
      v-model:open="backupStore.exportDialogOpen"
      :busy="backupStore.exportBusy"
      :submitting="backupStore.exporting"
      :saved-password-count="backupStore.savedPasswordCount"
      @export="backupStore.executeExport"
    />

    <BackupImportDialog
      v-if="importDialogMounted"
      v-model:open="backupStore.importDialogOpen"
      :summary="backupStore.importSummary"
      :busy="backupStore.importing"
      :passphrase-error="backupStore.importPassphraseError"
      :active-vpn-name="backupStore.activeVpnName"
      :update-blocked-reason="backupStore.updateBlockedReason"
      @confirm="backupStore.executeImport"
      @clear-error="backupStore.clearImportPassphraseError"
    />
  </div>
</template>
