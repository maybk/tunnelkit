<script setup lang="ts">
import { computed, watch } from 'vue'
import UpdateAvailableSection from '@/components/update/UpdateAvailableSection.vue'
import UpdateProgressSection from '@/components/update/UpdateProgressSection.vue'
import { isProgressUpdatePhase } from '@/domain/update'
import { buildUpdateViewModel } from '@/presentation/update'
import { useDesktopWindowStore } from '@/stores/useDesktopWindowStore'
import { useUpdateStore } from '@/stores/useUpdateStore'
import { useVpnStore } from '@/stores/useVpnStore'

const desktopWin = useDesktopWindowStore()
const updateStore = useUpdateStore()
const vpnStore = useVpnStore()

const view = computed(() =>
  buildUpdateViewModel({
    phase: updateStore.phase,
    updateInfo: updateStore.info,
    progress: updateStore.progress,
    vpnActive: vpnStore.state.status !== 'disconnected',
  }),
)

const showProgress = computed(() => isProgressUpdatePhase(updateStore.phase))

const closeWindow = () => {
  if (updateStore.isLocked) return
  void desktopWin.close()
}

// 独立更新窗口仅承接可更新与下载安装流程；若外部重新检查确认已无新版本，自动静默收起。
watch(
  () => updateStore.phase,
  (phase) => {
    if (phase === 'upToDate') {
      closeWindow()
    }
  },
)

const handleSkip = async (version: string) => {
  const saved = await updateStore.skip(version)
  if (saved) {
    closeWindow()
  }
}

const handleOpenRelease = async (url: string) => {
  const opened = await updateStore.openRelease(url)
  if (opened && !updateStore.info?.canSelfUpdate) {
    closeWindow()
  }
}
</script>

<template>
  <section data-testid="updater-view" :data-phase="updateStore.phase" class="h-full w-full">
    <UpdateAvailableSection
      v-if="updateStore.phase === 'available'"
      :info="updateStore.info"
      :view="view"
      :busy="updateStore.isActionBusy"
      @download="updateStore.download()"
      @open-release="handleOpenRelease"
      @skip="handleSkip"
    />

    <UpdateProgressSection
      v-else-if="showProgress"
      :phase="updateStore.phase"
      :view="view"
      :canceling="updateStore.isCanceling"
      :installing="updateStore.isStartingInstall"
      @cancel="updateStore.cancel()"
      @install="updateStore.install()"
    />
  </section>
</template>
