<script setup lang="ts">
import { computed, defineAsyncComponent } from 'vue'
import { useRoute } from 'vue-router'

const WorkbenchLayout = defineAsyncComponent(() => import('@/layouts/WorkbenchLayout.vue'))
const UpdaterLayout = defineAsyncComponent(() => import('@/layouts/UpdaterLayout.vue'))

const route = useRoute()

const activeLayout = computed(() => {
  if (route.matched.length === 0) return null
  return route.meta.layout === 'updater' ? UpdaterLayout : WorkbenchLayout
})
</script>

<template>
  <component :is="activeLayout" v-if="activeLayout" />
</template>
