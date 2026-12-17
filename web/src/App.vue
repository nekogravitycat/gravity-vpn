<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import {
  Check,
  Copy,
  History,
  Info,
  LayoutGrid,
  List,
  LoaderCircle,
  Plus,
  RefreshCw,
  Server as ServerIcon,
  TriangleAlert,
  X,
} from "@lucide/vue";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import ServerDialog from "./ServerDialog.vue";
import ProfileDialog from "./ProfileDialog.vue";
import ServerActions from "./ServerActions.vue";
import StatusBadge from "./StatusBadge.vue";
import DetailsDialog from "./DetailsDialog.vue";
import { useLocalStorage, useMediaQuery } from "@vueuse/core";
import {
  busyStatus,
  downloadable,
  expired,
  remaining,
  request,
  serverClock,
  stamp,
  type Server,
} from "./lib/lifecycle";

const rows = ref<Server[]>([]);
const now = ref(0),
  online = ref(false),
  loading = ref(false),
  failed = ref(false);
const history = ref(false),
  notice = ref(""),
  issue = ref(""),
  copied = ref("");
const busy = ref(""),
  removing = ref(""),
  editing = ref(""),
  creating = ref(false),
  showing = ref(""),
  inspecting = ref("");
const selected = computed(() => rows.value.find((s) => s.id === editing.value));
// Hide the profile as soon as the server can no longer serve it.
const shown = computed(() =>
  rows.value.find((s) => s.id === showing.value && downloadable(s, now.value)),
);
const inspected = computed(() =>
  rows.value.find((s) => s.id === inspecting.value),
);
const target = computed(() => rows.value.find((s) => s.id === removing.value));
const active = computed(() =>
  rows.value.filter((s) => s.status !== "destroyed"),
);
const visible = computed(() =>
  history.value
    ? rows.value.filter((s) => s.status === "destroyed")
    : active.value,
);
const wide = useMediaQuery("(min-width: 760px)");
const layout = useLocalStorage<"cards" | "list">("gravity-vpn:view", "cards");
const listed = computed(() => layout.value === "list");
let clock = serverClock(0),
  tick: number,
  poll: number,
  revision = 0;
async function refresh(force = false) {
  if (loading.value && !force) return;
  const id = ++revision;
  loading.value = true;
  try {
    const result = await request<{ server_time: number; servers: Server[] }>(
      "servers",
    );
    if (id !== revision) return;
    clock = serverClock(result.server_time);
    now.value = clock();
    rows.value = result.servers;
    online.value = true;
    failed.value = false;
  } catch {
    if (id === revision) {
      online.value = false;
      failed.value = true;
    }
  } finally {
    if (id === revision) loading.value = false;
  }
}
function resume() {
  if (!document.hidden) void refresh(true);
}
onMounted(() => {
  void refresh();
  tick = window.setInterval(() => {
    if (now.value) now.value = clock();
  }, 250);
  poll = window.setInterval(() => void refresh(), 4000);
  document.addEventListener("visibilitychange", resume);
});
onUnmounted(() => {
  clearInterval(tick);
  clearInterval(poll);
  document.removeEventListener("visibilitychange", resume);
});
function close() {
  creating.value = false;
  editing.value = "";
}
function saved(id: string) {
  notice.value =
    (creating.value ? "Deployment queued" : "Expiry updated") + " · " + id;
  issue.value = "";
  history.value = false;
  close();
  void refresh(true);
}
async function remove(s: Server) {
  if (busy.value) return;
  busy.value = s.id;
  issue.value = "";
  notice.value = "";
  try {
    await request("servers/" + s.id, { method: "DELETE" });
    notice.value = "Cleanup requested · " + s.id;
  } catch {
    issue.value =
      "Could not confirm cleanup. Check the server status and retry.";
  } finally {
    busy.value = "";
    removing.value = "";
    void refresh(true);
  }
}
async function copy(s: Server) {
  try {
    await navigator.clipboard.writeText(s.public_ip);
    copied.value = s.id;
    setTimeout(() => (copied.value = ""), 1600);
  } catch {
    issue.value = "Copy the public IP manually.";
  }
}
</script>
<template>
  <header>
    <div class="wrap bar">
      <div class="brand">
        <svg
          width="34"
          height="34"
          viewBox="0 0 36 36"
          fill="none"
          stroke="currentColor"
          aria-hidden="true"
        >
          <circle cx="18" cy="18" r="11.6" stroke-width="2.5" />
          <path
            d="M8 15C-9 33 8 30 20 22S42 2 26 9"
            stroke-width="2.5"
            stroke-linecap="round"
          />
          <circle cx="18" cy="18" r="3" fill="currentColor" />
        </svg>
        Gravity <span>VPN</span>
      </div>
      <div class="sync">
        <i :class="{ ok: online }" />{{
          online ? "Live updates" : failed ? "Updates paused" : "Syncing…"
        }}
        <Button
          variant="ghost"
          size="icon"
          aria-label="Refresh servers"
          :disabled="loading"
          @click="refresh(true)"
          ><RefreshCw :class="{ 'animate-spin': loading }"
        /></Button>
      </div>
    </div>
  </header>
  <main class="wrap">
    <div class="heading">
      <div>
        <h1>Servers</h1>
        <p class="muted">Manage your WireGuard servers on Vultr.</p>
      </div>
      <Button size="lg" :disabled="!online" @click="creating = true"
        ><Plus />Create server</Button
      >
    </div>
    <nav aria-label="Server lists">
      <button :aria-pressed="!history" @click="history = false">
        <ServerIcon />Active <b>{{ active.length }}</b>
      </button>
      <button :aria-pressed="history" @click="history = true">
        <History />History <b>{{ rows.length - active.length }}</b>
      </button>
      <div class="views" role="group" aria-label="View">
        <button
          :aria-pressed="layout === 'cards'"
          aria-label="Card view"
          title="Card view"
          @click="layout = 'cards'"
        >
          <LayoutGrid />
        </button>
        <button
          :aria-pressed="layout === 'list'"
          aria-label="List view"
          title="List view"
          @click="layout = 'list'"
        >
          <List />
        </button>
      </div>
    </nav>
    <div v-if="failed" role="alert" class="warning">
      Unable to refresh servers. Status may be outdated.
      <button class="underline" @click="refresh(true)">Retry</button>
    </div>
    <div
      v-if="issue || notice"
      :class="issue ? 'warning' : 'notice'"
      role="status"
    >
      {{ issue || notice
      }}<button
        aria-label="Dismiss"
        @click="
          issue = '';
          notice = '';
        "
      >
        <X class="size-4" />
      </button>
    </div>
    <ul v-if="visible.length && listed && !wide" class="compact">
      <li v-for="s in visible" :key="s.id">
        <div class="compact-top">
          <div class="min-w-0">
            <strong>{{ s.region.toUpperCase() }}</strong>
            <span class="mono muted"> · {{ s.plan }}</span>
          </div>
          <StatusBadge :server="s" :now="now" />
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Details"
            title="Details"
            @click="inspecting = s.id"
            ><Info
          /></Button>
        </div>
        <p v-if="!history" class="time" :class="{ late: expired(s, now) }">
          {{ remaining(s.expires_at, now) }}
        </p>
        <p v-else class="muted">
          {{ s.expires_at === null ? "Permanent" : stamp(s.expires_at) }}
        </p>
        <p v-if="busyStatus(s)" class="muted progress">
          <LoaderCircle class="animate-spin size-4" />{{ s.progress }}
        </p>
        <p
          v-if="!history && (s.cleanup_risk || expired(s, now))"
          class="warning"
        >
          <TriangleAlert class="size-4 inline" />
          {{ expired(s, now) ? "Overdue. " : "" }}Charges may continue until
          cleanup is confirmed.
        </p>
        <ServerActions
          v-if="!history && (s.status !== 'destroying' || s.cleanup_failed)"
          :server="s"
          :now="now"
          :online="online"
          :busy="!!busy"
          hide-details
          @profile="showing = s.id"
          @edit="editing = s.id"
          @remove="removing = s.id"
          @retry="remove(s)"
        />
      </li>
    </ul>
    <div v-else-if="visible.length && listed" class="list">
      <table>
        <thead>
          <tr>
            <th>Server</th>
            <th>Status</th>
            <th>Public IP</th>
            <th>Created</th>
            <th>Expiry</th>
            <th v-if="!history">Remaining</th>
            <th><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody v-for="s in visible" :key="s.id">
          <tr>
            <td>
              <strong>{{ s.region.toUpperCase() }}</strong>
              <span class="mono muted block">{{ s.plan }}</span>
              <span class="mono muted id block">{{ s.id }}</span>
            </td>
            <td>
              <StatusBadge :server="s" :now="now" />
            </td>
            <td>
              <span class="mono">{{ s.public_ip || "Pending" }}</span>
              <Button
                v-if="s.public_ip"
                variant="ghost"
                size="icon-sm"
                aria-label="Copy public IP"
                @click="copy(s)"
                ><Check v-if="copied === s.id" /><Copy v-else
              /></Button>
            </td>
            <td>{{ stamp(s.created_at) }}</td>
            <td>
              {{ s.expires_at === null ? "Permanent" : stamp(s.expires_at) }}
            </td>
            <td v-if="!history" class="time" :class="{ late: expired(s, now) }">
              {{ remaining(s.expires_at, now) }}
            </td>
            <td>
              <ServerActions
                :server="s"
                :now="now"
                :online="online"
                :busy="!!busy"
                :history="history"
                @profile="showing = s.id"
                @edit="editing = s.id"
                @remove="removing = s.id"
                @retry="remove(s)"
                @details="inspecting = s.id"
              />
            </td>
          </tr>
          <tr
            v-if="
              busyStatus(s) || (!history && (s.cleanup_risk || expired(s, now)))
            "
            class="detail"
          >
            <td :colspan="history ? 6 : 7">
              <p v-if="busyStatus(s)" class="muted progress">
                <LoaderCircle class="animate-spin size-4" />{{ s.progress }}
              </p>
              <p
                v-if="!history && (s.cleanup_risk || expired(s, now))"
                class="warning"
              >
                <TriangleAlert class="size-4 inline" />
                {{ expired(s, now) ? "Overdue. " : "" }}Charges may continue
                until cleanup is confirmed.
                <span v-if="s.retry_at"
                  >Next retry {{ stamp(s.retry_at) }}.</span
                >
              </p>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <section v-else-if="visible.length" class="cards">
      <article v-for="s in visible" :key="s.id">
        <div class="cardtop">
          <div class="server-icon"><ServerIcon /></div>
          <div class="min-w-0">
            <h2>{{ s.region.toUpperCase() }}</h2>
            <p class="mono muted">{{ s.plan }}</p>
          </div>
          <StatusBadge :server="s" :now="now" />
          <Button
            variant="ghost"
            size="icon-sm"
            aria-label="Details"
            title="Details"
            @click="inspecting = s.id"
            ><Info
          /></Button>
        </div>
        <div class="ip">
          Public IP <strong>{{ s.public_ip || "Pending" }}</strong>
          <Button
            v-if="s.public_ip"
            variant="ghost"
            size="icon-sm"
            aria-label="Copy public IP"
            @click="copy(s)"
            ><Check v-if="copied === s.id" /><Copy v-else
          /></Button>
        </div>
        <dl>
          <div>
            <dt>Expiry</dt>
            <dd>
              {{ s.expires_at === null ? "Permanent" : stamp(s.expires_at) }}
            </dd>
          </div>
          <div v-if="!history">
            <dt>Remaining</dt>
            <dd class="time" :class="{ late: expired(s, now) }">
              {{ remaining(s.expires_at, now) }}
            </dd>
          </div>
        </dl>
        <p v-if="busyStatus(s)" class="muted progress">
          <LoaderCircle class="animate-spin size-4" />{{ s.progress }}
        </p>
        <p
          v-if="!history && (s.cleanup_risk || expired(s, now))"
          class="warning"
        >
          <TriangleAlert class="size-4 inline" />
          {{ expired(s, now) ? "Overdue. " : "" }}Charges may continue until
          cleanup is confirmed.
          <span v-if="s.retry_at">Next retry {{ stamp(s.retry_at) }}.</span>
        </p>
        <ServerActions
          v-if="!history && (s.status !== 'destroying' || s.cleanup_failed)"
          hide-details
          :server="s"
          :now="now"
          :online="online"
          :busy="!!busy"
          @profile="showing = s.id"
          @edit="editing = s.id"
          @remove="removing = s.id"
          @retry="remove(s)"
        />
      </article>
    </section>
    <section v-else-if="!failed" class="empty">
      <LoaderCircle v-if="!online" class="animate-spin" />
      <template v-else>
        <svg class="art" viewBox="0 0 320 148" fill="none" aria-hidden="true">
          <g stroke="currentColor" stroke-opacity=".32">
            <ellipse
              cx="160"
              cy="78"
              rx="129"
              ry="37"
              transform="rotate(-14 160 78)"
              stroke-dasharray="4 5"
            />
            <ellipse
              cx="160"
              cy="78"
              rx="113"
              ry="40"
              transform="rotate(18 160 78)"
            />
          </g>
          <g fill="currentColor">
            <circle cx="54" cy="46" r="3" />
            <circle cx="270" cy="35" r="3" />
            <circle cx="82" cy="125" r="2" />
          </g>
          <g
            v-for="y in [42, 21, 0]"
            :key="y"
            :transform="'translate(160 ' + (y + 42) + ')'"
            stroke="currentColor"
            stroke-linejoin="round"
          >
            <path d="M-47 0v16L0 38l47-22V0" fill="#102d2b" />
            <path d="M-47 0 0-21 47 0 0 22Z" fill="#18423c" />
            <path d="M0 22v15m-36-23 11 5" stroke-width="2" />
            <circle cx="33" cy="15" r="1.5" fill="currentColor" />
          </g>
        </svg>
        <h2>{{ history ? "No server history" : "No active servers" }}</h2>
        <p class="muted">
          {{
            history
              ? "Destroyed servers will appear here."
              : "Create a server to get a WireGuard profile for your VPN client."
          }}
        </p>
        <Button v-if="!history" variant="outline" @click="creating = true"
          ><Plus />Create your first server</Button
        >
      </template>
    </section>
  </main>
  <ServerDialog
    v-if="creating || selected"
    :server="selected"
    :now="now"
    :online="online"
    @close="close"
    @saved="saved"
    @refresh="refresh(true)"
  />
  <DetailsDialog
    v-if="inspected"
    :server="inspected"
    :now="now"
    @close="inspecting = ''"
  />
  <ProfileDialog
    v-if="shown"
    :key="shown.id"
    :server="shown"
    @close="showing = ''"
  />
  <Dialog
    v-if="target"
    open
    @update:open="
      (v) => {
        if (!v && !busy) removing = '';
      }
    "
  >
    <DialogContent :show-close-button="!busy" class="sm:max-w-md p-6"
      ><DialogTitle>{{
        target.status === "provisioning"
          ? "Cancel deployment?"
          : "Destroy server?"
      }}</DialogTitle>
      <DialogDescription class="break-words"
        >This permanently removes {{ target.region.toUpperCase() }} ·
        {{ target.id }} and its profile. Charges may continue until Vultr
        confirms removal.</DialogDescription
      >
      <DialogFooter
        ><Button variant="outline" :disabled="!!busy" @click="removing = ''"
          >Keep server</Button
        >
        <Button
          variant="destructive"
          :disabled="!!busy || !online || target.status === 'destroyed'"
          @click="remove(target)"
          >{{
            target.status === "provisioning"
              ? "Cancel deployment"
              : "Destroy server"
          }}</Button
        ></DialogFooter
      >
    </DialogContent></Dialog
  >
</template>
