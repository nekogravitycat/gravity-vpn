<script setup lang="ts">
import { ref, watch, computed, onMounted } from "vue";
import { LoaderCircle, TriangleAlert } from "@lucide/vue";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import SearchSelect from "@/components/SearchSelect.vue";
import {
  catalog,
  deadline,
  editable,
  HTTPError,
  localTime,
  price,
  request,
  stamp,
  type Duration,
  type Plan,
  type Region,
  type Server,
} from "@/lib/lifecycle";

const props = defineProps<{ server?: Server; now: number; online: boolean }>();
const emit = defineEmits<{ close: []; saved: [id: string]; refresh: [] }>();
const regions = ref<Region[]>([]),
  plans = ref<Plan[]>([]);
const region = ref(""),
  plan = ref("");
const loading = ref(""),
  catalogError = ref(""),
  error = ref("");
const busy = ref(false),
  confirmed = ref(false);
const duration = ref<Duration>(props.server?.expires_at ? "Custom" : 1);
const custom = ref(
  props.server?.expires_at ? localTime(props.server.expires_at) : "",
);
const durations: Duration[] = [1, 3, 6, 24, "Custom", "Permanent"];
const ambiguous = ref(false);
let pending: { key: string; body: string } | undefined;
let sequence = 0;

async function load(fresh = false) {
  const current = ++sequence;
  const id = region.value;
  plan.value = "";
  plans.value = [];
  error.value = "";
  catalogError.value = "";
  loading.value = id ? "plans" : "regions";
  try {
    if (!id) {
      const result = await catalog<{ regions: Region[] }>("regions", fresh);
      if (current !== sequence) return;
      regions.value = [...result.regions].sort((a, b) =>
        a.city.localeCompare(b.city),
      );
      if (!regions.value.length)
        catalogError.value = "No regions are available right now.";
    } else {
      const result = await catalog<{ plans: Plan[] }>(
        "plans?region=" + encodeURIComponent(id),
        fresh,
      );
      if (current !== sequence) return;
      plans.value = [...result.plans].sort(
        (a, b) => a.monthly_cost - b.monthly_cost,
      );
      plan.value = plans.value[0]?.id ?? "";
      if (!plans.value.length)
        catalogError.value = "No plans available here. Try another region.";
    }
  } catch {
    if (current === sequence)
      catalogError.value = "Could not load " + loading.value + ".";
  } finally {
    if (current === sequence) loading.value = "";
  }
}
onMounted(() => {
  if (!props.server) void load();
});
watch(region, () => load(), { flush: "sync" });
const regionOptions = computed(() =>
  regions.value.map((r) => ({
    value: r.id,
    label: r.city + ", " + r.country,
    hint: r.id.toUpperCase(),
  })),
);
const planOptions = computed(() =>
  plans.value.map((p) => ({
    value: p.id,
    label:
      p.vcpu_count +
      " vCPU · " +
      p.ram / 1024 +
      " GB · " +
      p.disk +
      " GB · " +
      price(p.monthly_cost),
    hint: p.id,
  })),
);
watch(duration, () => {
  confirmed.value = false;
  error.value = "";
});
watch([region, plan, duration, custom], () => {
  pending = undefined;
  ambiguous.value = false;
  error.value = "";
});
const allowed = computed(
  () =>
    props.online &&
    (props.server ? editable(props.server, props.now) : !!plan.value) &&
    (duration.value !== "Permanent" || confirmed.value),
);
async function submit() {
  if (!allowed.value || busy.value) return;
  error.value = "";
  if (!pending) {
    try {
      const expires_at = deadline(duration.value, custom.value, props.now);
      pending = {
        key: crypto.randomUUID(),
        body: JSON.stringify(
          props.server
            ? { expires_at }
            : { region: region.value, plan: plan.value, expires_at },
        ),
      };
    } catch {
      error.value = "Select a valid future local date and time.";
      return;
    }
  }
  busy.value = true;
  try {
    const result = await request<{ id: string }>(
      "servers" + (props.server ? "/" + props.server.id + "/ttl" : ""),
      {
        method: props.server ? "PATCH" : "POST",
        headers: {
          "Content-Type": "application/json",
          "Idempotency-Key": pending.key,
        },
        body: pending.body,
      },
    );
    emit("saved", result.id);
  } catch (e) {
    if (e instanceof HTTPError && e.status === 409) {
      emit("refresh");
      error.value =
        "The server or request changed. Check its status before trying again.";
    } else if (e instanceof HTTPError && e.status === 429) {
      pending = undefined;
      ambiguous.value = false;
      error.value =
        "The server limit is reached. Delete a server, or wait for its cleanup to finish, before creating another.";
    } else if (e instanceof HTTPError && e.status === 400) {
      pending = undefined;
      ambiguous.value = false;
      error.value =
        "Check the expiry and plan availability. The server may limit the duration.";
      if (!props.server)
        void load(true).then(() => {
          error.value = "Check the expiry and select an available plan.";
        });
    } else {
      ambiguous.value = true;
      error.value =
        "Could not confirm the request. Retry to send the same request safely.";
    }
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <Dialog
    open
    @update:open="
      (value) => {
        if (!value && !busy) emit('close');
      }
    "
  >
    <DialogContent
      class="sm:max-w-[480px] p-6 max-h-[92dvh] overflow-y-auto"
      :show-close-button="!busy"
    >
      <DialogHeader>
        <DialogTitle class="text-xl">{{
          server ? "Edit expiry" : "Create server"
        }}</DialogTitle>
        <DialogDescription>{{
          server
            ? server.region.toUpperCase() + " · " + server.id
            : "Deploy a WireGuard server on Vultr."
        }}</DialogDescription>
      </DialogHeader>
      <form @submit.prevent="submit">
        <fieldset :disabled="busy" class="space-y-5">
          <template v-if="!server">
            <div class="field">
              <label for="server-region">Region</label>
              <SearchSelect
                id="server-region"
                v-model="region"
                :options="regionOptions"
                :disabled="!regions.length"
                :placeholder="
                  loading === 'regions'
                    ? 'Loading regions…'
                    : 'Search city, country or code'
                "
              />
            </div>
            <div class="field">
              <label for="server-plan">Plan</label>
              <SearchSelect
                id="server-plan"
                v-model="plan"
                :options="planOptions"
                :disabled="!plans.length"
                :placeholder="
                  loading === 'plans'
                    ? 'Loading plans…'
                    : region
                      ? 'Search plans'
                      : 'Choose a region first'
                "
              />
            </div>
            <div v-if="catalogError" class="warning" role="alert">
              {{ catalogError }}
              <button type="button" class="underline" @click="load(true)">
                Retry
              </button>
            </div>
          </template>
          <p v-else class="muted">
            Current expiry ·
            {{ server.expires_at ? stamp(server.expires_at) : "Permanent" }}
          </p>
          <fieldset>
            <legend class="mb-2 font-medium">Expires in</legend>
            <div class="durations">
              <button
                type="button"
                v-for="item in durations"
                :key="item"
                :aria-pressed="item === duration"
                @click="duration = item"
              >
                {{ typeof item === "number" ? item + "h" : item }}
              </button>
            </div>
            <div v-if="duration === 'Custom'" class="field mt-3">
              <label for="server-deadline">Local date and time</label>
              <input
                id="server-deadline"
                type="datetime-local"
                required
                v-model="custom"
              />
            </div>
            <label
              v-if="duration === 'Permanent'"
              class="warning flex items-start gap-3 mt-3"
              ><Checkbox v-model="confirmed" class="mt-0.5" />I understand Vultr
              will keep charging until this server is destroyed.</label
            >
          </fieldset>
          <p class="muted text-[13px] leading-relaxed">
            {{
              server
                ? "Durations start when you save."
                : "Queue and setup time count toward expiry."
            }}
            Charges may continue until cleanup finishes.
          </p>
        </fieldset>
        <p
          class="warning mt-3"
          role="alert"
          v-if="error || !online || (server && !allowed && server.cleanup_risk)"
        >
          <TriangleAlert class="inline size-4" />
          {{
            error ||
            (!online
              ? "Waiting for a server update."
              : "This server can no longer be edited.")
          }}
        </p>
        <DialogFooter class="mt-6">
          <Button
            type="button"
            variant="outline"
            :disabled="busy"
            @click="emit('close')"
            >Cancel</Button
          >
          <Button type="submit" :disabled="busy || !allowed"
            ><LoaderCircle v-if="busy" class="animate-spin" />{{
              ambiguous
                ? "Retry request"
                : server
                  ? "Save expiry"
                  : "Create server"
            }}</Button
          >
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
</template>
