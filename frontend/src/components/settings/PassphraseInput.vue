<script setup lang="ts">
import { ref } from 'vue'
import { Eye, EyeOff } from '@lucide/vue'
import AppInput from '@/components/base/AppInput.vue'

defineOptions({ inheritAttrs: false })

const model = defineModel<string>({ default: '' })

const props = withDefaults(
  defineProps<{
    id?: string
    disabled?: boolean
    placeholder?: string
    autocomplete?: string
    ariaLabel?: string
    toggleAriaLabel?: string
    testId?: string
    invalid?: boolean
    describedBy?: string
  }>(),
  {
    id: undefined,
    disabled: false,
    placeholder: '',
    autocomplete: 'off',
    ariaLabel: undefined,
    toggleAriaLabel: '切换口令可见性',
    testId: undefined,
    invalid: false,
    describedBy: undefined,
  },
)

const emit = defineEmits<{
  blur: [event: FocusEvent]
  enter: [event: KeyboardEvent]
}>()

const visible = ref(false)

defineExpose({
  resetVisibility() {
    visible.value = false
  },
})
</script>

<template>
  <div class="relative min-w-0">
    <AppInput
      :id="props.id"
      v-model="model"
      :type="visible ? 'text' : 'password'"
      :autocomplete="props.autocomplete"
      :disabled="props.disabled"
      :aria-label="props.ariaLabel"
      :aria-invalid="props.invalid || undefined"
      :aria-describedby="props.describedBy"
      :data-testid="props.testId"
      :placeholder="props.placeholder"
      class="pr-9"
      @blur="emit('blur', $event)"
      @keydown.enter.prevent="emit('enter', $event)"
    />
    <button
      type="button"
      :aria-label="props.toggleAriaLabel"
      :aria-pressed="visible"
      :disabled="props.disabled"
      class="absolute top-1/2 right-1.5 flex size-6 -translate-y-1/2 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors outline-none before:absolute before:-inset-1.5 hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:opacity-50"
      @click="visible = !visible"
    >
      <EyeOff v-if="visible" class="size-3.5" aria-hidden="true" />
      <Eye v-else class="size-3.5" aria-hidden="true" />
    </button>
  </div>
</template>
