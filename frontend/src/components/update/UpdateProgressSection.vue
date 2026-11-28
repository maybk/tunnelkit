<script setup lang="ts">
import AppButton from '@/components/base/button/AppButton.vue'
import BrandMark from '@/components/common/BrandMark.vue'
import type { UpdateViewModel } from '@/presentation/update'
import type { UpdatePhase } from '@/types/update'

withDefaults(
  defineProps<{
    phase: UpdatePhase
    view: UpdateViewModel
    canceling?: boolean
    installing?: boolean
  }>(),
  {
    canceling: false,
    installing: false,
  },
)

const emit = defineEmits<{
  cancel: []
  install: []
}>()
</script>

<template>
  <div class="flex h-full w-full items-center px-7">
    <div class="flex w-full items-start gap-4">
      <div
        class="mt-0.5 flex size-14 shrink-0 items-center justify-center rounded-xl bg-card p-2.5 shadow-xs ring-1 ring-foreground/10"
      >
        <BrandMark class="size-full" />
      </div>

      <div class="min-w-0 flex-1">
        <h1
          class="truncate text-title leading-snug font-semibold tracking-tight"
          :class="view.isLocked ? '' : 'pr-6'"
        >
          {{ view.title }}
        </h1>

        <p class="sr-only">{{ view.description }}</p>

        <div data-testid="update-progress" class="mt-4.5">
          <div
            role="progressbar"
            aria-label="更新进度"
            :aria-valuenow="view.isIndeterminate ? undefined : view.progressPercent"
            aria-valuemin="0"
            aria-valuemax="100"
            class="h-2 w-full overflow-hidden rounded-full bg-muted"
          >
            <div
              v-if="view.isIndeterminate"
              class="update-progress-indeterminate h-full w-2/5 rounded-full bg-primary"
            />
            <div
              v-else-if="phase === 'ready'"
              class="h-full w-full rounded-full bg-primary/25 dark:bg-primary/35"
            />
            <div
              v-else
              class="h-full rounded-full bg-primary motion-safe:transition-[width] motion-safe:duration-150 motion-safe:ease-out"
              :style="{ width: `${view.progressPercent}%` }"
            />
          </div>
        </div>

        <div class="mt-6 flex min-h-8.5 items-center justify-between gap-3">
          <span
            role="status"
            data-testid="update-progress-meta"
            class="min-w-0 truncate text-body text-muted-foreground tabular-nums"
          >
            {{ view.metaText }}
          </span>

          <div class="flex shrink-0 items-center gap-2">
            <AppButton
              v-if="phase === 'downloading' || phase === 'verifying'"
              type="button"
              variant="secondary"
              data-testid="update-cancel-btn"
              class="px-4"
              :disabled="phase !== 'downloading' || canceling"
              @click="emit('cancel')"
            >
              {{ canceling ? '取消中…' : '取消' }}
            </AppButton>

            <AppButton
              v-else-if="phase === 'ready'"
              type="button"
              data-testid="update-install-btn"
              class="px-4"
              :disabled="installing"
              @click="emit('install')"
            >
              安装并重启
            </AppButton>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
