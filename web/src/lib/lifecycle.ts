export interface Server {
  id: string;
  region: string;
  plan: string;
  public_ip: string;
  created_at: number;
  expires_at: number | null;
  status: "provisioning" | "ready" | "destroying" | "destroyed" | "error";
  progress: string;
  error: string;
  cleanup_risk: boolean;
  cleanup_failed: boolean;
  overdue: boolean;
  retry_at: number | null;
}
export interface Region {
  id: string;
  city: string;
  country: string;
}
export interface Plan {
  id: string;
  vcpu_count: number;
  ram: number;
  disk: number;
  monthly_cost: number;
}
export type Duration = 1 | 3 | 6 | 24 | "Custom" | "Permanent";

export function serverClock(seconds: number, received = performance.now()) {
  return (tick = performance.now()) =>
    seconds + Math.floor((tick - received) / 1000);
}
export function deadline(duration: Duration, local: string, now: number) {
  if (duration === "Permanent") return null;
  if (duration !== "Custom") return now + duration * 3600;
  const date = new Date(local);
  const value = Math.floor(date.getTime() / 1000);
  if (!Number.isFinite(value) || value <= now || localTime(value) !== local)
    throw Error("Select a future local date and time.");
  return value;
}
export function localTime(seconds: number) {
  const date = new Date(seconds * 1000);
  return new Date((seconds - date.getTimezoneOffset() * 60) * 1000)
    .toISOString()
    .slice(0, 16);
}
export function stamp(seconds: number) {
  return new Date(seconds * 1000).toLocaleString("en-US", {
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  });
}
export function remaining(end: number | null, now: number) {
  if (end === null) return "Permanent";
  const left = end - now;
  if (left <= 0) return "Expired";
  const days = Math.floor(left / 86400);
  const time = [
    Math.floor(left / 3600) % 24,
    Math.floor(left / 60) % 60,
    left % 60,
  ]
    .map((v) => String(v).padStart(2, "0"))
    .join(":");
  return (days ? days + "d " : "") + time;
}
export function expired(s: Server, now: number) {
  return s.overdue || (s.expires_at !== null && s.expires_at <= now);
}
export function editable(s: Server, now: number) {
  return (
    !s.cleanup_risk &&
    !expired(s, now) &&
    (s.status === "provisioning" || s.status === "ready")
  );
}
export function downloadable(s: Server, now: number) {
  return s.status === "ready" && editable(s, now);
}

export function statusLabel(s: Server, now: number) {
  if (s.status === "destroyed") return s.error ? "Failed" : "Destroyed";
  if (s.cleanup_failed) return "Cleanup failed";
  if (s.status === "destroying") return "Destroying";
  if (expired(s, now)) return "Overdue";
  return s.status[0]!.toUpperCase() + s.status.slice(1);
}
export function statusTone(s: Server, now: number) {
  if (s.status === "ready" && !expired(s, now) && !s.cleanup_failed)
    return "ok";
  if (s.status === "provisioning" && !expired(s, now)) return "working";
  if (
    s.cleanup_failed ||
    s.status === "error" ||
    (s.status === "destroyed" && s.error) ||
    (s.status !== "destroyed" && expired(s, now))
  )
    return "risk";
  return "";
}
export function busyStatus(s: Server) {
  return s.status === "provisioning" || s.status === "destroying";
}
/** The error and the latest progress as one line, e.g. "Deployment failed · Cleanup confirmed". */
export function summary(s: Server) {
  return [...new Set([s.error, s.progress].filter(Boolean))].join(" · ");
}

export class HTTPError extends Error {
  status: number;
  constructor(status: number) {
    super("Request failed");
    this.status = status;
  }
}
export async function request<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const res = await fetch("/api/" + path, {
    signal: AbortSignal.timeout(40000),
    redirect: "error",
    ...options,
  });
  if (!res.ok) throw new HTTPError(res.status);
  return res.json();
}
// Catalog responses are reused for the page's lifetime, matching the server's cache.
const CATALOG_TTL = 10 * 60 * 1000;
const catalogCache = new Map<string, { at: number; value: Promise<unknown> }>();
export function catalog<T>(path: string, fresh = false): Promise<T> {
  const hit = catalogCache.get(path);
  if (!fresh && hit && Date.now() - hit.at < CATALOG_TTL)
    return hit.value as Promise<T>;
  const value = request<T>(path);
  catalogCache.set(path, { at: Date.now(), value });
  value.catch(() => {
    if (catalogCache.get(path)?.value === value) catalogCache.delete(path);
  });
  return value;
}
export function forgetCatalog() {
  catalogCache.clear();
}

export function price(cost: number) {
  return "$" + (Number.isInteger(cost) ? cost : cost.toFixed(2)) + "/mo";
}

export async function profile(id: string) {
  const res = await fetch("/api/servers/" + id + "/profile", {
    redirect: "error",
    cache: "no-store",
    signal: AbortSignal.timeout(15000),
  });
  if (
    !res.ok ||
    !res.headers.get("content-disposition")?.startsWith("attachment")
  )
    throw new HTTPError(res.status);
  return res.text();
}
export function save(id: string, text: string) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(
    new Blob([text], { type: "application/octet-stream" }),
  );
  link.download = "gravity-" + id + ".conf";
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 30000);
}
