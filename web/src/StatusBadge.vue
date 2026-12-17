<script setup lang="ts">
import { statusLabel, statusTone, type Server } from "@/lib/lifecycle";
defineProps<{ server: Server; now: number }>();
</script>
<template>
  <span class="badge" :class="statusTone(server, now)"
    ><i />{{ statusLabel(server, now) }}</span
  >
</template>
