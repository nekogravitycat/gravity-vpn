<script setup lang="ts">
import { LoaderCircle, TriangleAlert } from "@lucide/vue";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import StatusBadge from "./StatusBadge.vue";
import {
  busyStatus,
  expired,
  remaining,
  stamp,
  summary,
  type Server,
} from "@/lib/lifecycle";

defineProps<{ server: Server; now: number }>();
const emit = defineEmits<{ close: [] }>();
</script>
<template>
  <Dialog
    open
    @update:open="
      (value) => {
        if (!value) emit('close');
      }
    "
  >
    <DialogContent class="sm:max-w-[440px] p-6">
      <DialogHeader>
        <DialogTitle class="text-xl flex items-center gap-3"
          >{{ server.region.toUpperCase() }}
          <StatusBadge :server="server" :now="now" style="margin-left: 0"
        /></DialogTitle>
        <DialogDescription class="mono">{{ server.plan }}</DialogDescription>
      </DialogHeader>
      <dl class="details">
        <div>
          <dt>Public IP</dt>
          <dd class="mono">{{ server.public_ip || "Pending" }}</dd>
        </div>
        <div>
          <dt>Created</dt>
          <dd>{{ stamp(server.created_at) }}</dd>
        </div>
        <div>
          <dt>Expiry</dt>
          <dd>
            {{
              server.expires_at === null
                ? "Permanent"
                : stamp(server.expires_at)
            }}
          </dd>
        </div>
        <div v-if="server.status !== 'destroyed'">
          <dt>Remaining</dt>
          <dd class="time" :class="{ late: expired(server, now) }">
            {{ remaining(server.expires_at, now) }}
          </dd>
        </div>
        <div v-if="server.retry_at">
          <dt>Next cleanup retry</dt>
          <dd>{{ stamp(server.retry_at) }}</dd>
        </div>
        <div>
          <dt>Server ID</dt>
          <dd class="mono id">{{ server.id }}</dd>
        </div>
        <div v-if="summary(server)">
          <dt>Latest status</dt>
          <dd class="flex items-center gap-2">
            <LoaderCircle
              v-if="busyStatus(server)"
              class="animate-spin size-4 shrink-0"
            />{{ summary(server) }}
          </dd>
        </div>
      </dl>
      <p
        v-if="
          server.status !== 'destroyed' &&
          (server.cleanup_risk || expired(server, now))
        "
        class="warning"
      >
        <TriangleAlert class="size-4 inline" />
        {{ expired(server, now) ? "Overdue. " : "" }}Charges may continue until
        cleanup is confirmed.
      </p>
    </DialogContent>
  </Dialog>
</template>
