<template>
  <div
    class="pointer-events-none absolute inset-0 overflow-hidden bg-gradient-to-br from-gray-50 via-primary-50/30 to-gray-100 dark:from-dark-950 dark:via-dark-900 dark:to-dark-950"
    aria-hidden="true"
  >
    <div
      class="absolute -right-40 -top-40 rounded-full bg-primary-400/20 blur-3xl"
      :class="home ? 'h-96 w-96' : 'h-80 w-80'"
    ></div>
    <div
      class="absolute -bottom-40 -left-40 rounded-full bg-primary-500/15 blur-3xl"
      :class="home ? 'h-96 w-96' : 'h-80 w-80'"
    ></div>
    <template v-if="home">
      <div class="absolute left-1/3 top-1/4 h-72 w-72 rounded-full bg-primary-300/10 blur-3xl"></div>
      <div class="absolute bottom-1/4 right-1/4 h-64 w-64 rounded-full bg-primary-400/10 blur-3xl"></div>
    </template>
    <div
      v-else
      class="absolute left-1/2 top-1/2 h-96 w-96 -translate-x-1/2 -translate-y-1/2 rounded-full bg-primary-300/10 blur-3xl"
    ></div>
    <div
      class="absolute inset-0 bg-[linear-gradient(rgba(20,184,166,0.03)_1px,transparent_1px),linear-gradient(90deg,rgba(20,184,166,0.03)_1px,transparent_1px)] bg-[size:64px_64px]"
    ></div>
  </div>
</template>

<script setup lang="ts">
defineProps<{ home?: boolean }>()
</script>
