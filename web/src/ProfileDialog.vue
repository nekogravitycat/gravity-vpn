<script setup lang="ts">
import { onMounted, ref } from "vue";
import { ArrowDownToLine, LoaderCircle, TriangleAlert } from "@lucide/vue";
import QRCode from "qrcode";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { profile, save, type Server } from "@/lib/lifecycle";

const props = defineProps<{ server: Server }>();
const emit = defineEmits<{ close: [] }>();
const text = ref(""),
  qr = ref(""),
  error = ref("");

async function load() {
  error.value = "";
  try {
    text.value = await profile(props.server.id);
    qr.value = await QRCode.toDataURL(text.value, {
      errorCorrectionLevel: "M",
      margin: 2,
      width: 288,
    });
  } catch {
    error.value = "Profile unavailable. Check the latest status and expiry.";
  }
}
onMounted(load);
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
    <DialogContent class="sm:max-w-[400px] p-6">
      <DialogHeader>
        <DialogTitle class="text-xl">WireGuard profile</DialogTitle>
        <DialogDescription
          >{{ server.region.toUpperCase() }} ·
          {{ server.id }}</DialogDescription
        >
      </DialogHeader>
      <div class="profile-qr">
        <img
          v-if="qr"
          :src="qr"
          width="288"
          height="288"
          alt="WireGuard profile QR code"
        />
        <LoaderCircle v-else-if="!error" class="animate-spin" />
        <p v-else class="warning" role="alert">
          <TriangleAlert class="inline size-4" /> {{ error }}
          <button type="button" class="underline" @click="load">Retry</button>
        </p>
      </div>
      <p class="muted text-[13px] leading-relaxed">
        Scan with the WireGuard app on your phone, or download the file for
        desktop clients. Keep this profile private: it contains your key.
      </p>
      <DialogFooter>
        <Button type="button" variant="outline" @click="emit('close')"
          >Close</Button
        >
        <Button type="button" :disabled="!text" @click="save(server.id, text)"
          ><ArrowDownToLine />Download .conf</Button
        >
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
