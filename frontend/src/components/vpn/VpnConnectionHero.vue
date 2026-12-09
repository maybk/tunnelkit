<script setup lang="ts">
import { computed, type Component } from 'vue'
import {
  ArrowLeftRight,
  CheckCircle2,
  Globe,
  Loader2,
  Power,
  ShieldAlert,
  ShieldCheck,
  User,
} from '@lucide/vue'
import AppButton from '@/components/base/button/AppButton.vue'
import AppCard from '@/components/base/card/AppCard.vue'
import CopyButton from '@/components/common/CopyButton.vue'
import InlineAlert from '@/components/common/InlineAlert.vue'
import StateText from '@/components/common/StateText.vue'
import { useDisconnectFeedback } from '@/composables/useDisconnectFeedback'
import { getToneClasses } from '@/constants/tone'
import {
  resolveVpnHeroView,
  type VpnHeroActionIconKind,
  type VpnHeroIconKind,
} from '@/presentation/vpn'
import type { Profile } from '@/types/profile'
import type { VpnPendingAction, VpnState } from '@/types/vpn'
import { formatEndpoint } from '@/utils/network'

const HERO_ICONS: Record<VpnHeroIconKind, Component> = {
  connected: CheckCircle2,
  loading: Loader2,
  error: ShieldAlert,
  idle: Power,
}

const ACTION_ICONS: Record<VpnHeroActionIconKind, Component> = {
  power: Power,
  switch: ArrowLeftRight,
  loading: Loader2,
}

const props = withDefaults(
  defineProps<{
    profile: Profile
    state: VpnState
    busy?: boolean
    pendingAction?: VpnPendingAction | null
    canceling?: boolean
  }>(),
  {
    busy: false,
    canceling: false,
  },
)

const emit = defineEmits<{
  toggleConnect: []
  trustCert: []
}>()

const disconnectFeedback = useDisconnectFeedback({
  get profileId() {
    return props.profile.id
  },
  get pendingAction() {
    return props.pendingAction
  },
  get state() {
    return props.state
  },
  get busy() {
    return props.busy
  },
})

const heroView = computed(() =>
  resolveVpnHeroView({
    profileId: props.profile.id,
    state: props.state,
    busy: props.busy,
    pendingAction: props.pendingAction,
    canceling: props.canceling,
    disconnectFeedback: disconnectFeedback.value,
  }),
)

const heroTone = computed(() => getToneClasses(heroView.value.tone))
</script>

<template>
  <AppCard
    as="section"
    padding="none"
    :class="[
      'mx-6 px-5 py-4 transition-[box-shadow,background-color,border-color] duration-200 ease-(--ease-out-kit)',
      heroTone.surface,
    ]"
  >
    <div class="flex min-w-0 items-center justify-between gap-4">
      <div class="flex min-w-0 items-center gap-4">
        <div
          data-testid="hero-status-icon"
          :data-state="heroView.iconKind"
          :class="[
            'relative flex size-12 shrink-0 items-center justify-center rounded-xl border transition-[color,background-color,border-color] duration-200 ease-(--ease-out-kit)',
            heroTone.iconBox,
          ]"
        >
          <Transition
            enter-active-class="transition-[opacity,scale,filter] duration-200 ease-[cubic-bezier(0.2,0,0,1)]"
            enter-from-class="scale-50 opacity-0 blur-[3px]"
            leave-active-class="pointer-events-none absolute transition-[opacity,scale,filter] duration-150 ease-[cubic-bezier(0.2,0,0,1)]"
            leave-to-class="scale-50 opacity-0 blur-[3px]"
          >
            <component
              :is="HERO_ICONS[heroView.iconKind]"
              :key="heroView.iconKind"
              :class="[
                'size-6',
                heroView.iconKind === 'connected' && 'stroke-[2.2]',
                heroView.iconKind === 'loading' && 'motion-safe:animate-spin',
              ]"
              aria-hidden="true"
            />
          </Transition>
        </div>

        <div class="min-w-0 space-y-0.5">
          <h2 data-testid="hero-status-title" class="truncate text-title font-bold text-foreground">
            <StateText :text="heroView.title" :transition-key="heroView.title" />
          </h2>

          <div
            class="flex flex-wrap items-center gap-x-3.5 gap-y-0.5 text-caption text-muted-foreground"
          >
            <span class="inline-flex items-center gap-1 font-mono tabular-nums">
              <Globe class="size-3.5 opacity-75" aria-hidden="true" />
              {{ formatEndpoint(profile.host, profile.port) }}
            </span>
            <span class="inline-flex items-center gap-1">
              <User class="size-3.5 opacity-75" aria-hidden="true" />
              {{ profile.username || (profile.auth === 'saml' ? 'SAML SSO' : '—') }}
            </span>
          </div>
        </div>
      </div>

      <div class="app-no-drag shrink-0">
        <AppButton
          :variant="heroView.action.variant"
          size="lg"
          class="min-w-26 px-3 font-semibold"
          :disabled="heroView.action.disabled"
          :aria-busy="heroView.action.loading"
          data-testid="vpn-connect-toggle"
          @click="emit('toggleConnect')"
        >
          <component
            :is="ACTION_ICONS[heroView.action.iconKind]"
            :class="['size-4', heroView.action.loading && 'motion-safe:animate-spin']"
            aria-hidden="true"
          />
          <StateText :text="heroView.action.label" />
        </AppButton>
      </div>
    </div>

    <div v-if="heroView.error" data-testid="vpn-error-banner" class="mt-4">
      <InlineAlert tone="danger">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0 max-w-full space-y-1 break-words">
            <div class="flex items-center gap-1.5 font-semibold">
              <ShieldAlert class="size-4 shrink-0" />
              <span class="min-w-0 break-words">{{ heroView.error.message }}</span>
            </div>
            <p v-if="heroView.error.hint" class="pl-5 text-micro opacity-90">
              {{ heroView.error.hint }}
            </p>
            <div
              v-if="heroView.error.trustedCert"
              class="flex flex-wrap items-center gap-1.5 pl-5 font-mono text-micro opacity-85"
            >
              <span class="break-all">SHA-256: {{ heroView.error.trustedCert }}</span>
              <CopyButton :text="heroView.error.trustedCert" label="复制指纹" />
            </div>
          </div>

          <AppButton
            v-if="heroView.error.trustedCert"
            variant="outline"
            size="sm"
            data-testid="vpn-trust-cert-btn"
            class="shrink-0 bg-card text-foreground hover:bg-muted"
            @click="emit('trustCert')"
          >
            <ShieldCheck class="size-3.5 text-tone-success-fg" />
            信任此证书并重连
          </AppButton>
        </div>
      </InlineAlert>
    </div>
  </AppCard>
</template>
