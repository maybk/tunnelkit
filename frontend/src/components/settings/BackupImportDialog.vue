<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { GitMerge, KeyRound, Loader2, Replace } from '@lucide/vue'
import AppRadioGroup from '@/components/base/AppRadioGroup.vue'
import AppSwitch from '@/components/base/AppSwitch.vue'
import AppButton from '@/components/base/button/AppButton.vue'
import AppDialog from '@/components/common/AppDialog.vue'
import InlineAlert from '@/components/common/InlineAlert.vue'
import BackupModeOption from '@/components/settings/BackupModeOption.vue'
import BackupSummaryCard from '@/components/settings/BackupSummaryCard.vue'
import PassphraseInput from '@/components/settings/PassphraseInput.vue'
import {
  formatBackupImportConfirmLabel,
  formatBackupMergeDescription,
  formatBackupReplaceDescription,
} from '@/presentation/backup'
import type { BackupImportMode, BackupImportOptions, BackupInspectResult } from '@/types/backup'

const open = defineModel<boolean>('open', { required: true })

const props = withDefaults(
  defineProps<{
    summary: BackupInspectResult | null
    busy?: boolean
    passphraseError?: string
    activeVpnName?: string
    updateBlockedReason?: string
  }>(),
  {
    busy: false,
    passphraseError: '',
    activeVpnName: '',
    updateBlockedReason: '',
  },
)

const emit = defineEmits<{
  confirm: [options: BackupImportOptions]
  'clear-error': []
}>()

const selectedMode = ref<BackupImportMode>('merge')
const restoreSecrets = ref(Boolean(props.summary?.hasEncryptedSecrets))
const passphrase = ref('')
const frozenActiveVpnName = ref<string | null>(null)
const passphraseInputRef = ref<InstanceType<typeof PassphraseInput> | null>(null)
const cancelBtnRef = ref<{ $el?: HTMLElement } | null>(null)

const displayedActiveVpnName = computed(() =>
  props.busy && frozenActiveVpnName.value !== null
    ? frozenActiveVpnName.value
    : props.activeVpnName,
)
const hasLocalProfiles = computed(() => (props.summary?.localProfileCount ?? 0) > 0)
const effectiveMode = computed<BackupImportMode>(() =>
  hasLocalProfiles.value ? selectedMode.value : 'replace',
)
const isDestructiveReplace = computed(
  () => hasLocalProfiles.value && effectiveMode.value === 'replace',
)
const willDisconnectActiveVpn = computed(
  () => isDestructiveReplace.value && Boolean(displayedActiveVpnName.value),
)
const mergeNothingToAdd = computed(
  () =>
    hasLocalProfiles.value &&
    effectiveMode.value === 'merge' &&
    (props.summary?.newProfileCount ?? 0) === 0,
)
const hasEncryptedSecrets = computed(() => Boolean(props.summary?.hasEncryptedSecrets))
const needsPassphrase = computed(() => hasEncryptedSecrets.value && restoreSecrets.value)

const mergeDescription = computed(() =>
  props.summary ? formatBackupMergeDescription(props.summary) : '',
)
const replaceDescription = computed(() =>
  props.summary ? formatBackupReplaceDescription(props.summary, displayedActiveVpnName.value) : '',
)

const resetState = () => {
  selectedMode.value = 'merge'
  restoreSecrets.value = Boolean(props.summary?.hasEncryptedSecrets)
  passphrase.value = ''
  frozenActiveVpnName.value = null
  passphraseInputRef.value?.resetVisibility()
}

watch([open, () => props.summary?.filePath], resetState)
watch([passphrase, restoreSecrets], () => {
  if (props.passphraseError) emit('clear-error')
})
watch(
  () => props.busy,
  (isBusy) => {
    frozenActiveVpnName.value = isBusy ? props.activeVpnName : null
  },
)

const confirmDisabled = computed(
  () =>
    props.busy ||
    !props.summary ||
    Boolean(props.updateBlockedReason) ||
    mergeNothingToAdd.value ||
    (needsPassphrase.value && !passphrase.value),
)

const confirmLabel = computed(() =>
  formatBackupImportConfirmLabel({
    busy: props.busy,
    hasLocalProfiles: hasLocalProfiles.value,
    isDestructiveReplace: isDestructiveReplace.value,
    willDisconnectActiveVpn: willDisconnectActiveVpn.value,
  }),
)

const handleOpenAutoFocus = (event: Event) => {
  if (!needsPassphrase.value) {
    event.preventDefault()
    cancelBtnRef.value?.$el?.focus()
  }
}

const handleModeChange = (value: unknown) => {
  if (value === 'merge' || value === 'replace') {
    selectedMode.value = value
  }
}

const handleConfirm = () => {
  if (confirmDisabled.value || !props.summary) return
  emit('confirm', {
    mode: effectiveMode.value,
    restoreSecrets: needsPassphrase.value,
    passphrase: needsPassphrase.value ? passphrase.value : undefined,
  })
}

const handlePassphraseEnter = () => {
  // 高风险替换模式须显式点击红色确认按钮，避免回车误触覆盖本地配置。
  if (isDestructiveReplace.value) return
  handleConfirm()
}
</script>

<template>
  <AppDialog
    v-model:open="open"
    title="导入备份"
    size="md"
    :busy="props.busy"
    @open-auto-focus="handleOpenAutoFocus"
  >
    <div v-if="props.summary" class="space-y-3">
      <BackupSummaryCard :summary="props.summary" />

      <InlineAlert
        v-if="props.updateBlockedReason"
        tone="warning"
        data-testid="backup-import-busy-alert"
      >
        {{ props.updateBlockedReason }}
      </InlineAlert>

      <AppRadioGroup
        v-if="hasLocalProfiles"
        :model-value="selectedMode"
        data-testid="backup-import-mode-group"
        aria-label="选择导入方式"
        :disabled="props.busy"
        class="grid-cols-1 gap-2"
        @update:model-value="handleModeChange"
      >
        <BackupModeOption
          value="merge"
          test-id="backup-import-mode-merge"
          :icon="GitMerge"
          title="合并导入"
          :badge="props.summary.newProfileCount > 0 ? '推荐' : undefined"
          badge-tone="brand"
          :description="mergeDescription"
        />
        <BackupModeOption
          value="replace"
          test-id="backup-import-mode-replace"
          :icon="Replace"
          title="替换导入"
          tone="danger"
          :description="replaceDescription"
        />
      </AppRadioGroup>

      <div
        v-if="hasEncryptedSecrets"
        data-testid="backup-import-secrets-section"
        :class="[
          'space-y-2.5 rounded-xl border border-border/70 bg-muted/35 px-3.5 py-2.5 transition-opacity duration-150',
          mergeNothingToAdd && 'opacity-55',
        ]"
      >
        <div class="flex items-center justify-between gap-3">
          <span
            class="inline-flex items-center gap-1.5 text-caption font-semibold text-foreground tabular-nums"
          >
            <KeyRound class="size-3.5 text-tone-brand-fg" aria-hidden="true" />
            恢复连接密码（{{ props.summary.encryptedSecretCount }} 个）
          </span>
          <AppSwitch
            v-model="restoreSecrets"
            data-testid="backup-import-restore-secrets-switch"
            aria-label="恢复连接密码"
            :disabled="props.busy || mergeNothingToAdd"
          />
        </div>

        <div v-if="restoreSecrets" class="space-y-1.5">
          <PassphraseInput
            ref="passphraseInputRef"
            v-model="passphrase"
            autocomplete="current-password"
            aria-label="备份口令"
            :disabled="props.busy || mergeNothingToAdd"
            :invalid="Boolean(props.passphraseError)"
            :described-by="props.passphraseError ? 'backup-import-passphrase-error' : undefined"
            test-id="backup-import-passphrase-input"
            placeholder="输入导出时设置的口令"
            @enter="handlePassphraseEnter"
          />
          <p
            v-if="props.passphraseError"
            id="backup-import-passphrase-error"
            role="alert"
            class="text-micro font-medium text-tone-danger-fg"
          >
            {{ props.passphraseError }}
          </p>
        </div>

        <p
          v-else
          data-testid="backup-import-skip-secrets-note"
          class="text-micro leading-relaxed text-muted-foreground"
        >
          仅导入配置，密码可稍后在编辑时填写。
        </p>
      </div>

      <p
        v-else
        data-testid="backup-import-no-secrets-note"
        class="text-micro leading-relaxed text-muted-foreground"
      >
        该备份不含密码，导入后可按需补充。
      </p>
    </div>

    <template #footer>
      <AppButton
        ref="cancelBtnRef"
        type="button"
        variant="outline"
        size="sm"
        data-testid="backup-import-cancel-btn"
        :disabled="props.busy"
        @click="open = false"
      >
        取消
      </AppButton>
      <AppButton
        type="button"
        :variant="isDestructiveReplace ? 'destructive' : 'default'"
        size="sm"
        data-testid="confirm-import-backup-btn"
        :aria-busy="props.busy"
        :disabled="confirmDisabled"
        @click="handleConfirm"
      >
        <Loader2 v-if="props.busy" class="size-3.5 motion-safe:animate-spin" aria-hidden="true" />
        {{ confirmLabel }}
      </AppButton>
    </template>
  </AppDialog>
</template>
