<script setup lang="ts">
withDefaults(defineProps<{ size?: number | string }>(), { size: "1em" });
</script>

<template>
  <!-- Solid circle with a centered rounded-square cutout keeps stop readable at 13–14px. -->
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="currentColor"
    aria-hidden="true"
    class="block flex-none"
  >
    <path
      fill-rule="evenodd"
      clip-rule="evenodd"
      d="M12 2a10 10 0 1 1 0 20 10 10 0 1 1 0-20ZM9.5 8.2h5A1.3 1.3 0 0 1 15.8 9.5v5a1.3 1.3 0 0 1-1.3 1.3h-5A1.3 1.3 0 0 1 8.2 14.5v-5A1.3 1.3 0 0 1 9.5 8.2Z"
    />
  </svg>
</template>
