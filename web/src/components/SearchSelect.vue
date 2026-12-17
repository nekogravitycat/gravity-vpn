<script setup lang="ts">
import { computed } from "vue";
import { Check, ChevronDown } from "@lucide/vue";
import {
  ComboboxAnchor,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxItemIndicator,
  ComboboxPortal,
  ComboboxRoot,
  ComboboxTrigger,
  ComboboxViewport,
} from "reka-ui";

export interface Option {
  value: string;
  label: string;
  hint?: string;
}
const props = defineProps<{
  id: string;
  options: Option[];
  placeholder: string;
  disabled?: boolean;
}>();
const model = defineModel<string>({ required: true });
const labels = computed(
  () => new Map(props.options.map((o) => [o.value, o.label])),
);
</script>
<template>
  <ComboboxRoot
    v-model="model"
    :disabled="disabled"
    open-on-click
    class="search-select"
  >
    <ComboboxAnchor
      class="search-anchor"
      :data-disabled="disabled || undefined"
    >
      <ComboboxInput
        :id="id"
        :placeholder="placeholder"
        :display-value="(v: string) => labels.get(v) ?? ''"
        autocomplete="off"
      />
      <ComboboxTrigger class="search-trigger" aria-label="Show options"
        ><ChevronDown class="size-4"
      /></ComboboxTrigger>
    </ComboboxAnchor>
    <ComboboxPortal>
      <ComboboxContent
        position="popper"
        :side-offset="4"
        class="search-content"
      >
        <ComboboxViewport class="search-viewport">
          <ComboboxEmpty class="search-empty">No matches</ComboboxEmpty>
          <ComboboxItem
            v-for="o in options"
            :key="o.value"
            :value="o.value"
            :text-value="o.label + ' ' + (o.hint ?? '')"
            class="search-item"
          >
            <span class="min-w-0 truncate">{{ o.label }}</span>
            <span v-if="o.hint" class="search-hint">{{ o.hint }}</span>
            <ComboboxItemIndicator class="search-check"
              ><Check class="size-4"
            /></ComboboxItemIndicator>
          </ComboboxItem>
        </ComboboxViewport>
      </ComboboxContent>
    </ComboboxPortal>
  </ComboboxRoot>
</template>
