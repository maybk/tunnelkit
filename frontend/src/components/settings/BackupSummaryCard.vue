<script setup lang="ts">
import { computed } from 'vue'
import { FileArchive } from '@lucide/vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import { formatBackupExportedAt, formatBackupInspectStats } from '@/presentation/backup'
import type { BackupInspectResult } from '@/types/backup'

const props = defineProps<{
  summary: BackupInspectResult
}>()

const formattedExportedAt = computed(() => formatBackupExportedAt(props.summary.exportedAt))
const statsText = computed(() => formatBackupInspectStats(props.summary))
</script>

<template>
  <div class="space-y-2 rounded-xl border border-border/75 bg-muted/35 px-3.5 py-3">
    <div class="flex items-center gap-2.5">
      <span
        class="flex size-7 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground"
      >
        <FileArchive class="size-4" aria-hidden="true" />
      </span>
      <div class="min-w-0 flex-1">
        <p
          data-testid="backup-import-filename"
          class="truncate font-mono text-caption font-medium text-foreground"
          :title="props.summary.filePath"
        >
          {{ props.summary.fileName }}
        </p>
        <p v-if="formattedExportedAt" class="text-micro text-muted-foreground tabular-nums">
          导出于 {{ formattedExportedAt }}
        </p>
      </div>
      <StatusBadge
        size="xs"
        :tone="props.summary.hasEncryptedSecrets ? 'brand' : 'neutral'"
        data-testid="backup-import-secrets-badge"
      >
        {{ props.summary.hasEncryptedSecrets ? '含加密密码' : '仅配置' }}
      </StatusBadge>
    </div>
    <p
      data-testid="backup-import-stats"
      class="border-t border-border/50 pt-2 text-micro text-muted-foreground tabular-nums"
    >
      {{ statsText }}
    </p>
  </div>
</template>
