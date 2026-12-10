<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { KeyRound, Loader2, ShieldCheck } from '@lucide/vue'
import AppRadioGroup from '@/components/base/AppRadioGroup.vue'
import AppButton from '@/components/base/button/AppButton.vue'
import AppDialog from '@/components/common/AppDialog.vue'
import FieldGroup from '@/components/common/FieldGroup.vue'
import InlineAlert from '@/components/common/InlineAlert.vue'
import BackupModeOption from '@/components/settings/BackupModeOption.vue'
import PassphraseInput from '@/components/settings/PassphraseInput.vue'
import { BACKUP_PASSPHRASE_MAX_CHARS, BACKUP_PASSPHRASE_MIN_CHARS } from '@/presentation/backup'
import type { BackupExportMode, BackupExportOptions } from '@/types/backup'

const open = defineModel<boolean>('open', { required: true })

const props = withDefaults(
  defineProps<{
    busy?: boolean
    submitting?: boolean
    savedPasswordCount?: number
  }>(),
  {
    busy: false,
    submitting: false,
    savedPasswordCount: 0,
  },
)

const emit = defineEmits<{
  export: [options: BackupExportOptions]
}>()

const selectedMode = ref<BackupExportMode>('config-only')
const passphrase = ref('')
const confirmPassphrase = ref('')
const touchedPassphrase = ref(false)
const touchedConfirm = ref(false)
const passphraseInputRef = ref<InstanceType<typeof PassphraseInput> | null>(null)
const confirmInputRef = ref<InstanceType<typeof PassphraseInput> | null>(null)

const hasSavedPasswords = computed(() => props.savedPasswordCount > 0)
const includesSecrets = computed(() => selectedMode.value === 'with-secrets')

const resetForm = () => {
  selectedMode.value = 'config-only'
  passphrase.value = ''
  confirmPassphrase.value = ''
  touchedPassphrase.value = false
  touchedConfirm.value = false
  passphraseInputRef.value?.resetVisibility()
  confirmInputRef.value?.resetVisibility()
}

watch(open, resetForm)
watch(hasSavedPasswords, (available) => {
  if (!available && selectedMode.value === 'with-secrets') {
    selectedMode.value = 'config-only'
  }
})

const passphraseValidationError = computed(() => {
  if (!includesSecrets.value) return ''
  if (!passphrase.value) return '请输入口令'
  const len = Array.from(passphrase.value).length
  if (len < BACKUP_PASSPHRASE_MIN_CHARS) {
    return `至少需要 ${BACKUP_PASSPHRASE_MIN_CHARS} 个字符`
  }
  if (len > BACKUP_PASSPHRASE_MAX_CHARS) {
    return `不能超过 ${BACKUP_PASSPHRASE_MAX_CHARS} 个字符`
  }
  return ''
})

const confirmValidationError = computed(() => {
  if (!includesSecrets.value) return ''
  if (!confirmPassphrase.value) return '请再次输入口令'
  if (confirmPassphrase.value !== passphrase.value) return '两次输入的口令不一致'
  return ''
})

const displayedPassphraseError = computed(() =>
  touchedPassphrase.value ? passphraseValidationError.value : '',
)
const displayedConfirmError = computed(() =>
  touchedConfirm.value ? confirmValidationError.value : '',
)

const canSubmit = computed(() => {
  if (props.busy) return false
  if (!includesSecrets.value) return true
  return (
    hasSavedPasswords.value && !passphraseValidationError.value && !confirmValidationError.value
  )
})

const handleModeChange = (value: unknown) => {
  if (value === 'config-only') {
    selectedMode.value = 'config-only'
  } else if (value === 'with-secrets' && hasSavedPasswords.value) {
    selectedMode.value = 'with-secrets'
  }
}

const handleExport = () => {
  if (props.busy) return
  if (includesSecrets.value) {
    touchedPassphrase.value = true
    touchedConfirm.value = true
    if (!canSubmit.value) return
    emit('export', { includeSecrets: true, passphrase: passphrase.value })
    return
  }
  emit('export', { includeSecrets: false })
}
</script>

<template>
  <AppDialog v-model:open="open" title="导出备份" size="md" :busy="props.busy">
    <div class="space-y-3">
      <AppRadioGroup
        :model-value="selectedMode"
        data-testid="backup-export-mode-group"
        aria-label="选择导出方式"
        :disabled="props.busy"
        class="grid-cols-1 gap-2.5"
        @update:model-value="handleModeChange"
      >
        <BackupModeOption
          value="config-only"
          test-id="backup-mode-config-only"
          :icon="ShieldCheck"
          title="仅导出配置"
          badge="推荐"
          badge-tone="brand"
          description="包含全部连接配置与设置，不含密码。"
        />

        <BackupModeOption
          value="with-secrets"
          test-id="backup-mode-with-secrets"
          :icon="KeyRound"
          title="包含加密密码"
          :badge="hasSavedPasswords ? `${props.savedPasswordCount} 个密码` : undefined"
          badge-tone="neutral"
          badge-mono
          :disabled="props.busy || !hasSavedPasswords"
          :description="
            hasSavedPasswords
              ? '用口令加密已保存密码，换机输入口令即可恢复。'
              : '暂无已保存密码，选择「仅导出配置」即可。'
          "
        />
      </AppRadioGroup>

      <div v-if="includesSecrets" class="space-y-3">
        <InlineAlert tone="warning" data-testid="backup-secrets-warning">
          口令不会保存在本机，遗忘后将无法恢复密码。
        </InlineAlert>

        <div class="space-y-2.5 rounded-xl border border-border/70 bg-muted/35 px-3.5 py-3">
          <FieldGroup
            v-slot="{ fieldId, errorId, invalid }"
            label="设置口令"
            :error="displayedPassphraseError"
          >
            <PassphraseInput
              ref="passphraseInputRef"
              v-model="passphrase"
              :id="fieldId"
              autocomplete="new-password"
              :disabled="props.busy"
              :invalid="invalid"
              :described-by="errorId"
              test-id="backup-export-passphrase-input"
              placeholder="至少 8 个字符"
              @blur="touchedPassphrase = true"
              @enter="handleExport"
            />
          </FieldGroup>

          <FieldGroup
            v-slot="{ fieldId, errorId, invalid }"
            label="确认口令"
            :error="displayedConfirmError"
            class="border-t border-border/50 pt-2.5"
          >
            <PassphraseInput
              ref="confirmInputRef"
              v-model="confirmPassphrase"
              :id="fieldId"
              autocomplete="new-password"
              :disabled="props.busy"
              :invalid="invalid"
              :described-by="errorId"
              test-id="backup-export-passphrase-confirm-input"
              placeholder="再次输入口令"
              @blur="touchedConfirm = true"
              @enter="handleExport"
            />
          </FieldGroup>
        </div>
      </div>
    </div>

    <template #footer>
      <AppButton
        type="button"
        variant="outline"
        size="sm"
        data-testid="backup-export-cancel-btn"
        :disabled="props.busy"
        @click="open = false"
      >
        取消
      </AppButton>
      <AppButton
        type="button"
        size="sm"
        data-testid="backup-export-confirm-btn"
        :aria-busy="props.submitting"
        :disabled="props.busy || (includesSecrets && !canSubmit)"
        @click="handleExport"
      >
        <Loader2
          v-if="props.submitting"
          class="size-3.5 motion-safe:animate-spin"
          aria-hidden="true"
        />
        {{ props.submitting ? '正在导出…' : '导出备份' }}
      </AppButton>
    </template>
  </AppDialog>
</template>
