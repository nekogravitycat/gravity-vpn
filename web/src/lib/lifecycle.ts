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
export async function download(id: string) {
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
  const link = document.createElement("a");
  link.href = URL.createObjectURL(await res.blob());
  link.download = "gravity-" + id + ".conf";
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 30000);
}
