<template>
  <a-card class="app-card" v-bind="$attrs">
    <slot />
    <template v-for="name in namedSlots" :key="name" #[name]="slotProps">
      <slot :name="name" v-bind="slotProps" />
    </template>
  </a-card>
</template>

<script setup lang="ts">
import { computed, useSlots } from 'vue'
const slots = useSlots()
const namedSlots = computed(() => Object.keys(slots).filter(name => name !== 'default'))
</script>
