// Cliente da API do Quasar Logs.

export class ApiError extends Error {
  status: number;
  constructor(status: number, msg: string) {
    super(msg);
    this.status = status;
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { "X-QL-Request": "1" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const res = await fetch("/api/v1" + path, {
    method,
    headers,
    credentials: "same-origin",
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  let data: any = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!res.ok) {
    if (res.status === 401 && path !== "/auth/login") window.dispatchEvent(new Event("ql:unauthorized"));
    if (res.status === 403 && data?.error === "license_blocked") window.dispatchEvent(new Event("ql:license-blocked"));
    throw new ApiError(res.status, data?.error || `erro ${res.status}`);
  }
  return data as T;
}

// Licença da Central NQ (GET /license/status).
export interface LicenseStatus {
  enabled: boolean;
  allowed: boolean;
  reason?: string;
  notice?: string;
  customer_name?: string;
  plan_name?: string;
  instance_name?: string;
  central_url?: string;
  key_id?: string;
  valid_until?: string;
  last_check_at?: string;
  last_ok_at?: string;
  last_error?: string;
}

export const api = {
  get: <T>(p: string) => request<T>("GET", p),
  post: <T>(p: string, b?: unknown) => request<T>("POST", p, b ?? {}),
  put: <T>(p: string, b?: unknown) => request<T>("PUT", p, b ?? {}),
  del: <T>(p: string) => request<T>("DELETE", p),
};

// ---------------- tipos ----------------

export type Role = "admin" | "operator";

export interface User {
  id: number;
  username: string;
  name: string;
  role: Role;
  active: boolean;
  created_at: string;
  last_login_at: string | null;
}

export interface Meta {
  version: string;
  commit?: string;
  update_available?: string;
  system_name: string;
  timezone: string;
  silent_after_hours: number;
  user: User;
}

export interface Device {
  id: number;
  ip: string;
  name: string;
  description: string;
  kind: string;
  vendor: string;
  enabled: boolean;
  source: "manual" | "netquasar";
  external_id: string | null;
  created_at: string;
  updated_at: string;
  last_log_at: string | null;
  last_hostname: string;
  logs_24h: number;
  extra_ips?: string[]; // IPs extras vindos do NetQuasar (também autorizados)
}

export interface UnknownSource {
  ip: string;
  first_seen: string;
  last_seen: string;
  hits: number;
  last_hostname: string;
  last_message: string;
}

export interface LogEntry {
  id: number;
  received_at: string;
  reported_at: string | null;
  device_id: number | null;
  device_name: string;
  source_ip: string;
  hostname: string;
  facility: number;
  severity: number;
  program: string;
  message: string;
}

export interface IngestStats {
  received: number;
  stored: number;
  dropped_unknown: number;
  parse_errors: number;
  queue_len: number;
  rate_per_sec: number;
  connections: number;
  last_flush_error?: string;
  started_at: string;
}

export interface DashboardData {
  summary: {
    devices_total: number;
    devices_enabled: number;
    active_15m: number;
    silent: number;
    never: number;
    unknown_24h: number;
    logs_24h: number;
    by_severity: number[];
    hourly: { hour: string; count: number; bad: number }[];
    top: { id: number; name: string; ip: string; count: number; bad: number }[];
  };
  ingest: IngestStats;
  disk: { percent: number; total: number; free: number };
  db_size: number;
}

export interface Settings {
  general: { system_name: string; public_url: string; timezone: string; silent_after_hours: number };
  syslog: { udp_enabled: boolean; udp_port: number; tcp_enabled: boolean; tcp_port: number; whitelist_enabled: boolean };
  retention: { days: number; max_disk_percent: number };
  netquasar: {
    enabled: boolean;
    secret: string;
    netquasar_url: string;
    allowed_ips: string[];
    disable_missing_on_sync: boolean;
    api_key: string;
    pull_hours: number;
  };
  nat: NatSettings;
}

// ---------------- NAT agrupado (CGNAT) ----------------

export interface NatSettings {
  mode: "aggregate" | "raw" | "ignore";
  window_minutes: number;
  retention_days: number;
  max_size_mb: number;
}

export interface NatRow {
  id: number;
  first: string;
  last: string;
  device_id: number | null;
  device_name: string;
  source_ip: string;
  private_ip: string;
  public_ip: string;
  ports: number[];
  port_count: number;
  hits: number;
  protocols: string;
}

export interface NatStatus {
  stats: {
    mode: string;
    window_minutes: number;
    received: number;
    rows_stored: number;
    events_stored: number;
    ignored: number;
    discarded: number;
    lost: number;
    open_groups: number;
    pending: number;
    recv_per_sec: number;
    rows_per_min: number;
    paused: boolean;
    pause_reason?: string;
    paused_since?: string;
    last_error?: string;
  };
  storage: {
    at: string;
    bytes: number;
    cap_bytes: number;
    cap_auto: boolean;
    rows_estimate: number;
    growth_per_day: number;
    partitions: { name: string; day: string; bytes: number; rows_estimate: number }[] | null;
  };
  settings: NatSettings;
  disk: { percent: number; total: number; free: number };
}

export interface SettingsResponse {
  settings: Settings;
  webhook_url: string;
  rsyslog: { in_sync: boolean; helper_available: boolean };
}

// ---------------- utilitários ----------------

export const SEVERITIES = [
  { n: 0, key: "emerg", label: "Emergência" },
  { n: 1, key: "alert", label: "Alerta" },
  { n: 2, key: "crit", label: "Crítico" },
  { n: 3, key: "err", label: "Erro" },
  { n: 4, key: "warning", label: "Aviso" },
  { n: 5, key: "notice", label: "Notificação" },
  { n: 6, key: "info", label: "Info" },
  { n: 7, key: "debug", label: "Debug" },
];

export const KINDS: Record<string, string> = {
  olt: "OLT",
  mikrotik: "MikroTik",
  roteador: "Roteador",
  switch: "Switch",
  servidor: "Servidor",
  appliance: "Appliance (firewall/CGNAT)",
  outro: "Outro",
};

let tz = "America/Sao_Paulo";
export function setTimezone(t: string) {
  if (t) tz = t;
}

export function fmtDateTime(iso: string | null | undefined, withSeconds = true): string {
  if (!iso) return "—";
  const d = new Date(iso);
  try {
    return d.toLocaleString("pt-BR", {
      timeZone: tz,
      day: "2-digit",
      month: "2-digit",
      year: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: withSeconds ? "2-digit" : undefined,
    });
  } catch {
    return d.toLocaleString("pt-BR");
  }
}

// rótulo de um ponto do gráfico de volume: hora "14:00", dia "18/12" ou mês "dez/26"
export function fmtBucket(iso: string, by: "hour" | "day" | "month"): string {
  if (by === "hour") return fmtHour(iso);
  try {
    const o: Intl.DateTimeFormatOptions = by === "day" ? { timeZone: tz, day: "2-digit", month: "2-digit" } : { timeZone: tz, month: "short", year: "2-digit" };
    return new Date(iso).toLocaleDateString("pt-BR", o).replace(". de ", "/").replace(" de ", "/").replace(".", "");
  } catch {
    return iso.slice(0, by === "day" ? 10 : 7);
  }
}

export function fmtHour(iso: string): string {
  try {
    return new Date(iso).toLocaleTimeString("pt-BR", { timeZone: tz, hour: "2-digit", minute: "2-digit" });
  } catch {
    return iso.slice(11, 16);
  }
}

export function fmtNumber(n: number): string {
  return (n ?? 0).toLocaleString("pt-BR");
}

export function fmtBytes(n: number): string {
  if (!n || n < 0) return "—";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(n >= 10 || i === 0 ? 0 : 1)} ${u[i]}`;
}

export function timeAgo(iso: string | null): string {
  if (!iso) return "nunca";
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "agora";
  if (s < 3600) return `há ${Math.floor(s / 60)} min`;
  if (s < 86400) return `há ${Math.floor(s / 3600)} h`;
  return `há ${Math.floor(s / 86400)} d`;
}

export function getTimezone(): string {
  return tz;
}

// deslocamento (ms) do fuso configurado em relação ao UTC num instante
function tzOffset(at: number): number {
  try {
    const p = Object.fromEntries(
      new Intl.DateTimeFormat("en-US", {
        timeZone: tz,
        hourCycle: "h23",
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
      })
        .formatToParts(new Date(at))
        .map((x) => [x.type, x.value]),
    );
    return Date.UTC(+p.year, +p.month - 1, +p.day, +p.hour, +p.minute, +p.second) - Math.floor(at / 1000) * 1000;
  } catch {
    return -new Date(at).getTimezoneOffset() * 60e3;
  }
}

// "2026-12-16T10:00" (campo datetime-local) lido no fuso do sistema -> ISO UTC
export function zonedInputToISO(v: string): string {
  const m = v.match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?/);
  if (!m) return "";
  const asUTC = Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +(m[6] || 0));
  let t = asUTC - tzOffset(asUTC);
  t = asUTC - tzOffset(t); // segunda passada acerta a virada de horário de verão
  return new Date(t).toISOString();
}

// ISO -> valor para campo datetime-local, no fuso do sistema
export function isoToZonedInput(iso: string): string {
  const t = new Date(iso).getTime();
  if (isNaN(t)) return "";
  return new Date(t + tzOffset(t)).toISOString().slice(0, 16);
}

// normaliza para comparar sem acento e sem maiúsculas (filtros locais das listas)
export function norm(s: unknown): string {
  return String(s ?? "")
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase();
}

// filtro local: todas as palavras precisam aparecer em algum dos campos
export function matchText(q: string, ...fields: unknown[]): boolean {
  const words = norm(q).split(/\s+/).filter(Boolean);
  if (!words.length) return true;
  const hay = fields.map(norm).join(" \u0001 ");
  return words.every((w) => hay.includes(w));
}

export interface NatPair {
  device_id: number | null;
  device_name: string;
  source_ip: string;
  private_ip: string;
  public_ip: string;
  first: string;
  last: string;
  hits: number;
  groups: number;
}

// copyText copia para a área de transferência. Por http://IP (sem HTTPS) o navegador não oferece
// navigator.clipboard; nesse caso usa o jeito antigo (textarea + execCommand), que funciona em http.
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    /* tenta o jeito antigo */
  }
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  ta.style.position = "fixed";
  ta.style.opacity = "0";
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  ta.remove();
  return ok;
}
