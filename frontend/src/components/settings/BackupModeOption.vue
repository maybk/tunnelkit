<script setup lang="ts">
import type { Component } from 'vue'
import AppRadioGroupItem from '@/components/base/AppRadioGroupItem.vue'
import StatusBadge from '@/components/common/StatusBadge.vue'
import type { Tone } from '@/constants/tone'
import { cn } from '@/lib/utils'

const props = withDefaults(
  defineProps<{
    value: string
    title: string
    description: string
    icon: Component
    badge?: string
    badgeTone?: Tone
    badgeMono?: boolean
    tone?: 'brand' | 'danger'
    disabled?: boolean
    testId?: string
  }>(),
  {
    badge: undefined,
    badgeTone: 'brand',
    badgeMono: false,
    tone: 'brand',
    disabled: false,
    testId: undefined,
  },
)
</script>

<template>
  <AppRadioGroupItem
    :value="props.value"
    :disabled="props.disabled"
    :data-testid="props.testId"
    :class="
      cn(
        'group flex cursor-pointer items-start gap-3 rounded-xl border border-border/75 bg-card px-3.5 py-2.5 text-left transition-[color,background-color,border-color,box-shadow] duration-150 hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-60',
        props.tone === 'danger'
          ? 'data-[state=checked]:border-tone-danger-border data-[state=checked]:bg-tone-danger-soft/50 data-[state=checked]:ring-1 data-[state=checked]:ring-tone-danger-border'
          : 'data-[state=checked]:border-tone-brand-border data-[state=checked]:bg-tone-brand-soft/60 data-[state=checked]:ring-1 data-[state=checked]:ring-tone-brand-border',
      )
    "
  >
    <span
      :class="
        cn(
          'mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground transition-colors duration-150',
          props.tone === 'danger'
            ? 'group-data-[state=checked]:bg-tone-danger-soft group-data-[state=checked]:text-tone-danger-fg'
            : 'group-data-[state=checked]:bg-tone-brand-soft group-data-[state=checked]:text-tone-brand-fg',
        )
      "
    >
      <component :is="props.icon" class="size-4" aria-hidden="true" />
    </span>
    <span class="min-w-0 flex-1 space-y-0.5">
      <span class="flex items-center gap-2">
        <span class="text-caption font-semibold text-foreground">{{ props.title }}</span>
        <StatusBadge v-if="props.badge" :tone="props.badgeTone" :mono="props.badgeMono" size="xs">
          {{ props.badge }}
        </StatusBadge>
      </span>
      <span class="block text-micro leading-relaxed text-pretty text-muted-foreground tabular-nums">
        {{ props.description }}
      </span>
    </span>
  </AppRadioGroupItem>
</template>
