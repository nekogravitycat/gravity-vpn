<script setup lang="ts">
import { Clock3, Info, QrCode, RefreshCw, Trash2 } from "@lucide/vue";
import { Button } from "@/components/ui/button";
import { downloadable, editable, type Server } from "@/lib/lifecycle";

defineProps<{
  server: Server;
  now: number;
  online: boolean;
  busy: boolean;
  history?: boolean;
  hideDetails?: boolean;
}>();
const emit = defineEmits<{
  profile: [];
  edit: [];
  remove: [];
  retry: [];
  details: [];
}>();
</script>
<template>
  <div class="actions">
    <template v-if="!history">
      <Button
        v-if="server.status === 'ready'"
        variant="outline"
        :disabled="!online || busy || !downloadable(server, now)"
        @click="emit('profile')"
        ><QrCode />Profile</Button
      >
      <Button
        v-if="editable(server, now)"
        variant="ghost"
        :disabled="!online || busy"
        @click="emit('edit')"
        ><Clock3 />Edit expiry</Button
      >
      <Button
        v-if="server.cleanup_failed"
        variant="destructive"
        :disabled="busy || !online"
        @click="emit('retry')"
        ><RefreshCw />Retry cleanup</Button
      >
      <Button
        v-else-if="server.status !== 'destroying'"
        class="ml-auto danger"
        variant="ghost"
        size="icon"
        :disabled="!online || busy"
        :aria-label="
          server.status === 'provisioning'
            ? 'Cancel deployment'
            : 'Destroy server'
        "
        :title="
          server.status === 'provisioning'
            ? 'Cancel deployment'
            : 'Destroy server'
        "
        @click="emit('remove')"
        ><Trash2
      /></Button>
    </template>
    <Button
      v-if="!hideDetails"
      variant="ghost"
      size="icon"
      :class="{
        'ml-auto':
          history || server.cleanup_failed || server.status === 'destroying',
      }"
      aria-label="Details"
      title="Details"
      @click="emit('details')"
      ><Info
    /></Button>
  </div>
</template>
