// WapiX API client — dashboard yahin se gateway se baat karta hai.
// API key localStorage me rehti hai aur har request me Bearer bankar jaati hai.

import { resolveLang, translateStandalone } from './i18n';

export type InstanceState =
  | 'created'
  | 'link-pending'
  | 'connected'
  | 'disconnected'
  | 'restricted'
  | 'logged-out'
  | 'closed';

// Aakhri disconnect ka karan — connected na ho to dashboard me
// dikhta hai, taaki customer ko pata chale number kyun kata. (Charan 5)
export interface LastDisconnect {
  reason_code: number;
  detail: string;
  at: string;
}

export interface Instance {
  id: string;
  customer_id: string;
  name: string;
  phone: string;
  ad_jid: string;
  state: InstanceState;
  detail: string;
  restricted_until: string | null;
  // Profile photo hai ya nahi — photo ke bytes alag raaste se
  // aate hain (GET .../profile-photo), suchi bhaari nahi hoti.
  has_profile_photo?: boolean;
  profile_photo_updated_at?: string | null;
  last_disconnect: LastDisconnect | null;
  created_at: string;
  updated_at: string;
}

export interface LinkResult {
  instance_id: string;
  qr: string;
  pairing_code: string;
  state: InstanceState;
}

export type MediaType = 'image' | 'video' | 'document' | 'audio';

export interface QueuedMessage {
  message_id: string;
  instance_id: string;
  kind: string;
  media_type: string;
  status: string;
}

export interface Group {
  id: string;
  name: string;
  topic: string;
  participant_count: number;
  created_at: string;
}

export interface GroupMember {
  jid: string;
  phone: string;
  is_admin: boolean;
  is_super_admin: boolean;
  // Group banate/jodte samay is sadasya ki galti ka code (0 = theek).
  error_code: number;
}

const KEY_STORAGE = 'wapix_api_key';

export function loadApiKey(): string {
  return localStorage.getItem(KEY_STORAGE) ?? '';
}

export function saveApiKey(key: string): void {
  if (key) {
    localStorage.setItem(KEY_STORAGE, key);
  } else {
    localStorage.removeItem(KEY_STORAGE);
  }
}

// Gupt admin raaste ka saboot header — gupt page se jaane wali
// har API request par jaata hai, admin wali par bhi aur customer
// wale page (Instances/API Keys/Webhooks) ki request par bhi.
// Wajah: admin key se login ho to customer page default customer
// ke workspace ki tarah chalte hain, aur server admin key tabhi
// maanta hai jab ye saboot saath ho — bina iske wahan "key sahi
// nahi hai" wala error aata tha.
// Gupt shabd URL se aata hai; localStorage me ye kabhi save nahi
// hota: aam page par admin session ka koi nishan nahi rehna
// chahiye. Server gupt raaste wale page par hi admin nishan
// bhejta hai, isliye aam page se ye header kabhi nahi jaata.
declare global {
  interface Window {
    __WAPIX_ADMIN_PORTAL__?: boolean;
  }
}

export function isAdminPortal(): boolean {
  return typeof window !== 'undefined' && window.__WAPIX_ADMIN_PORTAL__ === true;
}

// Chuni bhasha server ko bhejo, taaki error sandesh usi bhasha
// me aaye (English / हिन्दी / 中文). resolveLang() pehli baar
// anumaan wali bhasha save bhi kar deta hai, isliye pehli visit
// par bhi header jaata hai — pehle localStorage khaali rehne se
// server ke error English me aate the jabki UI doosri bhasha me
// thi.
export function langHeader(): Record<string, string> {
  return { 'Accept-Language': resolveLang() };
}

// --- Har request ki samay-seema (timeout) ---
// Bina seema ke atki request page ko hamesha ke liye ghumati
// rehti thi (server soya ho / network atka ho). Aam request
// 30s; file upload/download ko zyada samay isliye, kyunki media
// 64 MB tak ki ho sakti hai aur dheeme network par 30s me
// chadhna/utarna mumkin nahi — wahan 120s rakha hai.
export const REQUEST_TIMEOUT_MS = 30_000;
export const UPLOAD_TIMEOUT_MS = 120_000;
export const DOWNLOAD_TIMEOUT_MS = 120_000;

// API galti — status server ka HTTP code hai (jawab aaya ho tab);
// code 'timeout'/'network' matlab jawab aaya hi nahi, warna
// server ke error jawab wala machine code hai ({"error": "...",
// "code": "maintenance_mode"}). Pehchan hamesha code se hoti hai,
// sandesh ke shabdon se nahi. Session jaanch isi se tay karti
// hai: sirf asal 401 par logout, baaki par session bacha rahe.
export type ApiError = Error & { status?: number; code?: string };

// Maintenance chalu ho to customer ki har API 503 +
// code "maintenance_mode" deti hai. App is ghatna par logout
// kiye bina maintenance parda dikhata hai; admin raaste par ye
// kabhi nahi uth-ta (admin chalta rehta hai).
export const MAINTENANCE_EVENT = 'wapix:maintenance';

export function isMaintenanceError(e: unknown): boolean {
  return (e as ApiError)?.code === 'maintenance_mode';
}

function apiError(message: string, extra?: Partial<ApiError>): ApiError {
  const err = new Error(message) as ApiError;
  if (extra?.status !== undefined) err.status = extra.status;
  if (extra?.code !== undefined) err.code = extra.code;
  return err;
}

// Server ka error sandesh + machine code, warna chuni bhasha me
// aam sandesh. Code wale jaane-pehchane sandesh dashboard apni
// bhasha me dikhata hai (i18n ka SERVER_ERROR_KEYS), isliye yahan
// sandesh jaisa hai waisa rakha jata hai.
function serverError(data: unknown, status: number): ApiError {
  const obj = data && typeof data === 'object' ? (data as Record<string, unknown>) : null;
  const msg =
    obj && 'error' in obj
      ? String(obj.error)
      : translateStandalone('err.requestFailed', { status });
  const code = obj && typeof obj.code === 'string' && obj.code ? obj.code : undefined;
  if (code === 'maintenance_mode' && !isAdminPortal() && typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent(MAINTENANCE_EVENT));
  }
  return apiError(msg, { status, code });
}

// Kaam ko samay-seema me chalao: seema beetne par AbortController
// request kaat deta hai aur chuni bhasha me timeout sandesh
// milta hai. Network tootne (TypeError) par bhi bhasha wala
// sandesh, browser ka angrezi "Failed to fetch" nahi. Seema
// sirf header tak nahi, poora jawab (body/blob) padhne tak
// lagu hai — isliye run() ke andar fetch ke saath padhna bhi hai.
export async function withTimeout<T>(
  timeoutMs: number,
  run: (signal: AbortSignal) => Promise<T>,
): Promise<T> {
  const controller = new AbortController();
  const timer = window.setTimeout(() => controller.abort(), timeoutMs);
  try {
    return await run(controller.signal);
  } catch (e) {
    if (controller.signal.aborted) {
      throw apiError(translateStandalone('err.requestTimeout'), { code: 'timeout' });
    }
    if (e instanceof TypeError) {
      throw apiError(translateStandalone('err.network'), { code: 'network' });
    }
    throw e;
  } finally {
    window.clearTimeout(timer);
  }
}

export function adminPathHeader(): Record<string, string> {
  if (!isAdminPortal()) return {};
  const seg = window.location.pathname.split('/').filter(Boolean)[0] ?? '';
  return seg ? { 'X-Wapix-Admin-Path': seg } : {};
}

async function requestForm<T>(apiKey: string, path: string, form: FormData, method = 'POST'): Promise<T> {
  // Media file upload hai (64 MB tak) — isliye lambi seema.
  return withTimeout(UPLOAD_TIMEOUT_MS, async (signal) => {
    const res = await fetch(path, {
      method,
      headers: { Authorization: `Bearer ${apiKey}`, ...langHeader(), ...adminPathHeader() },
      body: form,
      signal,
    });
    const data: unknown = await res.json().catch(() => null);
    if (!res.ok) throw serverError(data, res.status);
    return data as T;
  });
}

async function request<T>(
  apiKey: string,
  method: string,
  path: string,
  body?: unknown,
  timeoutMs: number = REQUEST_TIMEOUT_MS,
): Promise<T> {
  return withTimeout(timeoutMs, async (signal) => {
    const res = await fetch(path, {
      method,
      headers: {
        Authorization: `Bearer ${apiKey}`,
        ...langHeader(),
        ...adminPathHeader(),
        ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
      },
      body: body !== undefined ? JSON.stringify(body) : undefined,
      signal,
    });
    const data: unknown = await res.json().catch(() => null);
    // Status saath rakho — kuch jagah 404 ka matlab "abhi kuch
    // set nahi hai" hota hai, asal galti nahi (jaise ghoshna);
    // session jaanch sirf 401 par logout karti hai.
    if (!res.ok) throw serverError(data, res.status);
    return data as T;
  });
}

// Profile photo badalne ka jawab — photo hai ya nahi + kab badli.
export interface ProfilePhotoResult {
  has_profile_photo: boolean;
  profile_photo_updated_at: string | null;
}

// Photo ke bytes — auth header chahiye, isliye seedha <img src>
// nahi chalega; blob lekar page object URL banata hai. Photo na
// ho (404) to null, baaki galti par error.
//
// cache: 'no-store' zaroori hai:
// grahak ki photo ka pata har account ke liye ek hi hai, pehchan
// Authorization header se hoti hai — browser cache pate se banti
// hai, header se nahi, isliye dusre account me pehle ki photo
// dikh jaati thi. Page ke andar object URL cache (ui.tsx) hai,
// isliye baar-baar download bhi nahi hota.
async function fetchPhotoBlob(apiKey: string, path: string): Promise<Blob | null> {
  return withTimeout(DOWNLOAD_TIMEOUT_MS, async (signal) => {
    const res = await fetch(path, {
      headers: { Authorization: `Bearer ${apiKey}`, ...langHeader(), ...adminPathHeader() },
      cache: 'no-store',
      signal,
    });
    if (res.status === 404) return null;
    if (!res.ok) {
      const data: unknown = await res.json().catch(() => null);
      throw serverError(data, res.status);
    }
    return res.blob();
  });
}

function photoForm(file: File): FormData {
  const form = new FormData();
  form.set('file', file);
  return form;
}

export const api = {
  listInstances: (key: string) =>
    request<{ instances: Instance[] }>(key, 'GET', '/api/v1/instances').then((d) => d.instances),

  getInstance: (key: string, id: string) =>
    request<Instance>(key, 'GET', `/api/v1/instances/${encodeURIComponent(id)}`),

  createInstance: (key: string, name: string) =>
    request<Instance>(key, 'POST', '/api/v1/instances', { name }),

  // phone khali = QR code, phone diya = pairing code. Server ko
  // WhatsApp se judkar pehla QR/code laane me 30s se zyada lag sakta
  // hai, isliye is request ki seema 90s hai — warna sahi link bhi
  // beech me timeout dikha deta tha.
  linkInstance: (key: string, id: string, phone: string) =>
    request<LinkResult>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(id)}/link`,
      { phone: phone || undefined },
      90_000,
    ),

  logoutInstance: (key: string, id: string) =>
    request<{ instance_id: string; state: InstanceState }>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(id)}/logout`,
    ),

  // Naam badlo — sirf naam; baaki sab waisa hi rehta hai.
  renameInstance: (key: string, id: string, name: string) =>
    request<Instance>(key, 'PATCH', `/api/v1/instances/${encodeURIComponent(id)}`, { name }),

  // Khaali disconnect — slot aur login bacha rehta hai, dobara
  // link kiye bina reconnect ho sakta hai (logout se alag).
  disconnectInstance: (key: string, id: string) =>
    request<Instance>(key, 'POST', `/api/v1/instances/${encodeURIComponent(id)}/disconnect`),

  restartInstance: (key: string, id: string) =>
    request<Instance>(key, 'POST', `/api/v1/instances/${encodeURIComponent(id)}/restart`),

  deleteInstance: (key: string, id: string) =>
    request<{ instance_id: string; state: InstanceState }>(
      key,
      'DELETE',
      `/api/v1/instances/${encodeURIComponent(id)}`,
    ),

  // Instance ki profile photo — avatar par dikhti hai.
  fetchInstanceProfilePhoto: (key: string, id: string) =>
    fetchPhotoBlob(key, `/api/v1/instances/${encodeURIComponent(id)}/profile-photo`),

  uploadInstanceProfilePhoto: (key: string, id: string, file: File) =>
    requestForm<ProfilePhotoResult>(
      key,
      `/api/v1/instances/${encodeURIComponent(id)}/profile-photo`,
      photoForm(file),
    ),

  removeInstanceProfilePhoto: (key: string, id: string) =>
    request<ProfilePhotoResult>(
      key,
      'DELETE',
      `/api/v1/instances/${encodeURIComponent(id)}/profile-photo`,
    ),

  // Media URL se bhejo (queue se jayega, jawab me message ID).
  sendMediaUrl: (
    key: string,
    id: string,
    body: { to: string; type: MediaType; url: string; caption?: string },
  ) =>
    // Server pehle URL se media utaarta hai — badi file/dheema
    // source ho to aam seema kam padegi, isliye upload wali seema.
    request<QueuedMessage>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(id)}/messages/media`,
      body,
      UPLOAD_TIMEOUT_MS,
    ),

  // Media file upload karke bhejo.
  sendMediaFile: (
    key: string,
    id: string,
    body: { to: string; type: MediaType; caption?: string; file: File },
  ) => {
    const form = new FormData();
    form.set('to', body.to);
    form.set('type', body.type);
    if (body.caption) form.set('caption', body.caption);
    form.set('file', body.file);
    return requestForm<QueuedMessage>(
      key,
      `/api/v1/instances/${encodeURIComponent(id)}/messages/media`,
      form,
    );
  },

  sendGroupText: (key: string, id: string, groupId: string, text: string) =>
    request<QueuedMessage>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(id)}/messages/group`,
      { group_id: groupId, text },
    ),

  listGroups: (key: string, id: string) =>
    request<{ groups: Group[] }>(
      key,
      'GET',
      `/api/v1/instances/${encodeURIComponent(id)}/groups`,
    ).then((d) => d.groups),

  createGroup: (key: string, id: string, name: string, participants: string[]) =>
    request<Group>(key, 'POST', `/api/v1/instances/${encodeURIComponent(id)}/groups`, {
      name,
      participants,
    }),

  groupMembers: (key: string, id: string, groupId: string) =>
    request<{ members: GroupMember[] }>(
      key,
      'GET',
      `/api/v1/instances/${encodeURIComponent(id)}/groups/${encodeURIComponent(groupId)}/members`,
    ).then((d) => d.members),

  groupInviteLink: (key: string, id: string, groupId: string) =>
    request<{ group_id: string; invite_link: string }>(
      key,
      'GET',
      `/api/v1/instances/${encodeURIComponent(id)}/groups/${encodeURIComponent(groupId)}/invite-link`,
    ),
};

// --- Virtual WhatsApp chat ---
// Instance ki chat screen yahin se baat karti hai: chat suchi,
// baatcheet (purane/naye page), padha-nishan aur media bytes.
// Media ke liye auth header chahiye, isliye seedha <img src> nahi
// chalega — blob lekar object URL banana padta hai (page karta hai).

export type ChatMessageType =
  | 'text'
  | 'image'
  | 'video'
  | 'document'
  | 'audio'
  | 'sticker'
  | 'location'
  | 'contact'
  | 'reaction'
  | 'unknown';

export type ChatMessageStatus = 'received' | 'queued' | 'sending' | 'sent' | 'failed';

export interface ChatMessage {
  id: string;
  direction: 'in' | 'out';
  chat_jid: string;
  from: string;
  to: string;
  type: ChatMessageType;
  text: string;
  caption: string;
  file_name: string;
  mime_type: string;
  has_media: boolean;
  status: ChatMessageStatus;
  wa_message_id: string;
  created_at: string;
  // Asafal bhejne ka karan, server de to — na de to page apna
  // aam sandesh dikhata hai.
  error?: string | null;
}

export interface ChatSummary {
  chat_jid: string;
  phone: string;
  name: string;
  is_group: boolean;
  unread: number;
  last_at: string;
  last_message: ChatMessage | null;
}

function chatQuery(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') q.set(k, String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : '';
}

export const chatApi = {
  listChats: (
    key: string,
    instanceId: string,
    params: { q?: string; limit?: number; offset?: number } = {},
  ) =>
    request<{ chats: ChatSummary[] }>(
      key,
      'GET',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/chats${chatQuery({
        q: params.q,
        limit: params.limit,
        offset: params.offset,
      })}`,
    ).then((d) => d.chats ?? []),

  // before_id = isse purane, after_id = iske baad wale; jawab
  // hamesha purane se naye kram me aata hai.
  listMessages: (
    key: string,
    instanceId: string,
    params: { chatJid: string; limit?: number; beforeId?: string; afterId?: string },
  ) =>
    request<{ messages: ChatMessage[] }>(
      key,
      'GET',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/chats/messages${chatQuery({
        chat_jid: params.chatJid,
        limit: params.limit,
        before_id: params.beforeId,
        after_id: params.afterId,
      })}`,
    ).then((d) => d.messages ?? []),

  markRead: (key: string, instanceId: string, chatJid: string) =>
    request<{ ok: boolean }>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/chats/read`,
      { chat_jid: chatJid },
    ),

  // to = number (desh-code samet) ya group JID. Jawab queue wala
  // message hai; asal chat-pankti polling se dikhti hai.
  sendText: (key: string, instanceId: string, to: string, text: string) =>
    request<QueuedMessage>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/messages/text`,
      { to, text },
    ),

  // Media bytes — auth header ke saath blob; page object URL banata hai.
  // Video/document bade ho sakte hain, isliye download wali lambi seema.
  fetchMedia: async (key: string, instanceId: string, messageId: string): Promise<Blob> => {
    const path = `/api/v1/instances/${encodeURIComponent(instanceId)}/chats/media/${encodeURIComponent(messageId)}`;
    return withTimeout(DOWNLOAD_TIMEOUT_MS, async (signal) => {
      const res = await fetch(path, {
        headers: { Authorization: `Bearer ${key}`, ...langHeader(), ...adminPathHeader() },
        signal,
      });
      if (!res.ok) {
        const data: unknown = await res.json().catch(() => null);
        throw serverError(data, res.status);
      }
      return res.blob();
    });
  },
};

// --- Billing / Admin (Charan 3) ---

export type SubscriptionStatus = 'active' | 'grace' | 'suspended' | 'cancelled';

export interface Plan {
  id: string;
  name: string;
  instance_limit: number;
}

export interface Customer {
  id: string;
  name: string;
  email: string;
  plan: string;
  instance_limit: number;
  instances_used: number;
  instances_connected: number;
  subscription_status: SubscriptionStatus;
  subscription_ends_at: string | null;
  grace_ends_at: string | null;
  created_at: string;
  api_key?: string; // sirf naya customer banne par, ek baar
  // Admin ki rakhi rate limit — 0 ya null matlab system default.
  requests_per_minute?: number | null;
  messages_per_minute?: number | null;
  // Admin ki lagayi custom instance seema — null matlab plan wali
  // seema. instance_limit hamesha asal lagu seema hai.
  custom_instance_limit?: number | null;
  plan_instance_limit?: number;
  has_profile_photo?: boolean;
  profile_photo_updated_at?: string | null;
}

export interface BillingMe extends Customer {
  plans: Plan[];
}

export interface AdminOverview {
  customers: number;
  instances: number;
  instances_by_state: Record<string, number>;
  // Sehat wale ankde (Charan 5) — purane field bhi waise hi rahenge.
  instances_connected: number;
  instances_restricted: number;
  instances_logged_out: number;
  instances_disconnected: number;
  queue_total: number;
  disconnects_last_24h: number;
  queue_queued: number;
  queue_sending: number;
  messages_sent: number;
  messages_failed: number;
  plans: Plan[];
}

export interface AdminInstance extends Instance {
  customer_name: string;
  customer_plan: string;
}

export const billingApi = {
  me: (key: string) => request<BillingMe>(key, 'GET', '/api/v1/billing/me'),
};

// --- Admin controls ---
// Neeche wale saare endpoint admin contract ke hisaab se hain;
// aakar waisa hi rakha hai jaisa backend bana raha hai.

export interface ViewAsResult {
  token: string; // read-only session token
  customer: { id: string; name: string; email: string; plan: string };
}

export interface AdminMessage {
  id: string;
  customer_id: string;
  customer_name: string;
  instance_id: string;
  instance_name: string;
  to: string;
  kind: string;
  status: string; // queued | sending | sent | failed | cancelled
  error: string | null;
  created_at: string;
  sent_at: string | null;
}

export interface QueueState {
  paused: boolean;
  queued: number;
  sending: number;
}

export interface WebhookDelivery {
  id: string;
  instance_id: string;
  instance_name: string;
  event: string;
  event_id: string;
  url: string;
  status: string;
  attempts: number;
  last_error: string | null;
  created_at: string;
  updated_at: string;
}

export interface Announcement {
  title: string;
  body: string;
  active: boolean;
  updated_at?: string | null;
}

export interface AdminSettings {
  send_interval_ms: number;
  // Naye signup chalu hain ya nahi, aur maintenance mode —
  // purana server na bheje to undefined (UI default chalu/band).
  signup_enabled?: boolean;
  maintenance_mode?: boolean;
}

// Admin: customer ki API key — poori key kabhi nahi aati.
export interface AdminCustomerApiKey {
  id: string;
  name: string;
  instance_id: string | null;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
}

// Admin: customer ka dashboard session. Backend extra
// field (ip, device aadi) bhej sakta hai — jo mile UI dikhata
// hai, na mile to chhupa rehta hai.
export interface AdminCustomerSession {
  id: string;
  created_at?: string | null;
  expires_at?: string | null;
  revoked_at?: string | null;
  [key: string]: unknown;
}

export interface PlanPrice {
  amount: number | null; // null = keemat abhi tay nahi
  currency: string;
}

export type PlanPrices = Record<'starter' | 'growth' | 'business', PlanPrice>;

export interface AuditEntry {
  id: string;
  actor: string;
  action: string;
  target: string;
  detail: string;
  created_at: string;
}

function queryString(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') q.set(k, String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : '';
}

// Customer chhantni — khaali field matlab wo chhantni
// lagi hi nahi; server naam/email, sthiti, plan aur subscription
// samapti ke hisaab se chhanta hai.
export interface CustomerFilters {
  q?: string;
  status?: SubscriptionStatus;
  plan?: string;
  expiry?: 'expiring_7' | 'expiring_30' | 'expired' | 'no_expiry';
}

export const adminApi = {
  overview: (key: string) => request<AdminOverview>(key, 'GET', '/api/v1/admin/overview'),

  listCustomers: (key: string, filters: CustomerFilters = {}) =>
    request<{ customers: Customer[]; plans: Plan[] }>(
      key,
      'GET',
      `/api/v1/admin/customers${queryString({ ...filters })}`,
    ),

  // Chhanti hui customer suchi CSV file me — JSON nahi, isliye
  // auth header ke saath blob lekar browser me download karwana
  // hoga (backup download jaisa hi raasta, lambi samay-seema samet).
  exportCustomersCsv: async (key: string, filters: CustomerFilters = {}): Promise<Blob> => {
    const path = `/api/v1/admin/customers/export.csv${queryString({ ...filters })}`;
    return withTimeout(DOWNLOAD_TIMEOUT_MS, async (signal) => {
      const res = await fetch(path, {
        headers: { Authorization: `Bearer ${key}`, ...langHeader(), ...adminPathHeader() },
        signal,
      });
      if (!res.ok) {
        const data: unknown = await res.json().catch(() => null);
        throw serverError(data, res.status);
      }
      return res.blob();
    });
  },

  createCustomer: (
    key: string,
    body: { name: string; plan: string; subscription_ends_at?: string },
  ) => request<Customer>(key, 'POST', '/api/v1/admin/customers', body),

  updateCustomer: (
    key: string,
    id: string,
    body: {
      name?: string;
      email?: string;
      plan?: string;
      subscription_status?: string;
      subscription_ends_at?: string;
      grace_ends_at?: string;
    },
  ) => request<Customer>(key, 'PATCH', `/api/v1/admin/customers/${encodeURIComponent(id)}`, body),

  suspendCustomer: (key: string, id: string) =>
    request<Customer>(key, 'POST', `/api/v1/admin/customers/${encodeURIComponent(id)}/suspend`),

  activateCustomer: (key: string, id: string) =>
    request<Customer>(key, 'POST', `/api/v1/admin/customers/${encodeURIComponent(id)}/activate`),

  deleteCustomer: (key: string, id: string) =>
    request<{ ok: boolean }>(key, 'DELETE', `/api/v1/admin/customers/${encodeURIComponent(id)}`),

  // password na do to server asthayi password banakar ek baar deta hai.
  resetCustomerPassword: (key: string, id: string, password?: string) =>
    request<{ ok: boolean; temporary_password?: string }>(
      key,
      'POST',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/reset-password`,
      password ? { password } : {},
    ),

  viewAsCustomer: (key: string, id: string) =>
    request<ViewAsResult>(key, 'POST', `/api/v1/admin/customers/${encodeURIComponent(id)}/view-as`),

  // 0 bhejna matlab default par wapas.
  setCustomerRateLimit: (
    key: string,
    id: string,
    body: { requests_per_minute: number; messages_per_minute: number },
  ) =>
    request<Customer>(
      key,
      'PATCH',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/rate-limit`,
      body,
    ),

  // 0 bhejna matlab plan wali seema par wapas.
  setCustomerInstanceLimit: (
    key: string,
    id: string,
    body: { custom_instance_limit: number },
  ) =>
    request<Customer>(
      key,
      'PATCH',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/instance-limit`,
      body,
    ),

  listInstances: (key: string, state?: string) =>
    request<{ instances: AdminInstance[] }>(
      key,
      'GET',
      `/api/v1/admin/instances${queryString({ state })}`,
    ).then((d) => d.instances),

  disconnectInstance: (key: string, id: string) =>
    request<unknown>(key, 'POST', `/api/v1/admin/instances/${encodeURIComponent(id)}/disconnect`),

  logoutInstance: (key: string, id: string) =>
    request<unknown>(key, 'POST', `/api/v1/admin/instances/${encodeURIComponent(id)}/logout`),

  restartInstance: (key: string, id: string) =>
    request<unknown>(key, 'POST', `/api/v1/admin/instances/${encodeURIComponent(id)}/restart`),

  deleteInstance: (key: string, id: string) =>
    request<unknown>(key, 'DELETE', `/api/v1/admin/instances/${encodeURIComponent(id)}`),

  listMessages: (
    key: string,
    params: {
      customer_id?: string;
      instance_id?: string;
      status?: string;
      q?: string;
      limit: number;
      offset: number;
    },
  ) =>
    request<{ messages: AdminMessage[]; total: number }>(
      key,
      'GET',
      `/api/v1/admin/messages${queryString(params)}`,
    ),

  getQueue: (key: string) => request<QueueState>(key, 'GET', '/api/v1/admin/queue'),

  setQueuePaused: (key: string, paused: boolean) =>
    request<QueueState>(key, 'POST', '/api/v1/admin/queue', { paused }),

  listWebhookDeliveries: (
    key: string,
    params: { status?: string; limit: number; offset: number },
  ) =>
    request<{ deliveries: WebhookDelivery[]; total: number }>(
      key,
      'GET',
      `/api/v1/admin/webhook-deliveries${queryString(params)}`,
    ),

  getAnnouncement: (key: string) =>
    request<Announcement>(key, 'GET', '/api/v1/admin/announcement'),

  saveAnnouncement: (key: string, body: { title: string; body: string; active: boolean }) =>
    request<Announcement>(key, 'PUT', '/api/v1/admin/announcement', body),

  deleteAnnouncement: (key: string) =>
    request<{ ok: boolean }>(key, 'DELETE', '/api/v1/admin/announcement'),

  getSettings: (key: string) => request<AdminSettings>(key, 'GET', '/api/v1/admin/settings'),

  saveSettings: (key: string, body: AdminSettings) =>
    request<AdminSettings>(key, 'PUT', '/api/v1/admin/settings', body),

  getPlanPrices: (key: string) => request<PlanPrices>(key, 'GET', '/api/v1/admin/plan-prices'),

  savePlanPrices: (key: string, body: PlanPrices) =>
    request<PlanPrices>(key, 'PUT', '/api/v1/admin/plan-prices', body),

  listAuditLog: (
    key: string,
    params: { q?: string; action?: string; actor?: string; limit: number; offset: number },
  ) =>
    request<{ entries: AuditEntry[]; total: number }>(
      key,
      'GET',
      `/api/v1/admin/audit-log${queryString(params)}`,
    ),

  // Customer ki API keys — suchi, ek band, saari band.
  listCustomerApiKeys: (key: string, id: string) =>
    request<{ keys: AdminCustomerApiKey[] }>(
      key,
      'GET',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/api-keys`,
    ).then((d) => d.keys ?? []),

  revokeCustomerApiKey: (key: string, id: string, keyId: string) =>
    request<unknown>(
      key,
      'DELETE',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/api-keys/${encodeURIComponent(keyId)}`,
    ),

  revokeAllCustomerApiKeys: (key: string, id: string) =>
    request<{ revoked: number }>(
      key,
      'POST',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/api-keys/revoke-all`,
    ),

  // Customer ke dashboard session — suchi, ek band, saare band.
  listCustomerSessions: (key: string, id: string) =>
    request<{ sessions: AdminCustomerSession[] }>(
      key,
      'GET',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/sessions`,
    ).then((d) => d.sessions ?? []),

  revokeCustomerSession: (key: string, id: string, sessionId: string) =>
    request<unknown>(
      key,
      'DELETE',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/sessions/${encodeURIComponent(sessionId)}`,
    ),

  revokeAllCustomerSessions: (key: string, id: string) =>
    request<{ revoked: number }>(
      key,
      'POST',
      `/api/v1/admin/customers/${encodeURIComponent(id)}/sessions/revoke-all`,
    ),

  // Backup file hai, JSON nahi — blob lekar browser me download
  // karwana hoga. Naam server ke header se, warna apna rakha naam.
  downloadBackup: async (key: string): Promise<{ blob: Blob; filename: string }> => {
    const path = '/api/v1/admin/backup';
    // Backup file badi ho sakti hai — download wali lambi seema.
    return withTimeout(DOWNLOAD_TIMEOUT_MS, async (signal) => {
      const res = await fetch(path, {
        headers: { Authorization: `Bearer ${key}`, ...langHeader(), ...adminPathHeader() },
        signal,
      });
      if (!res.ok) {
        const data: unknown = await res.json().catch(() => null);
        throw serverError(data, res.status);
      }
      const disposition = res.headers.get('Content-Disposition') ?? '';
      const match = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(disposition);
      const filename = match ? decodeURIComponent(match[1]) : 'wapix-backup';
      return { blob: await res.blob(), filename };
    });
  },
};

// Customer dashboard ki ghoshna patti — active ho tabhi dikhti hai.
export const announcementApi = {
  get: (key: string) => request<Announcement>(key, 'GET', '/api/v1/announcement'),
};

// --- API Keys / Webhooks (Charan 4) ---

export interface ApiKeyRecord {
  id: string;
  customer_id: string;
  instance_id: string | null;
  name: string;
  prefix: string;
  created_at: string;
  revoked_at: string | null;
  // Aakhri baar ye key kab chali — null matlab abhi tak kabhi nahi.
  last_used_at?: string | null;
  key?: string; // poori key sirf banne par, ek baar
}

export interface WebhookInfo {
  instance_id: string;
  url: string;
  has_secret: boolean;
  status: 'set' | 'not-set';
}

export const keysApi = {
  list: (key: string) =>
    request<{ api_keys: ApiKeyRecord[] }>(key, 'GET', '/api/v1/api-keys').then((d) => d.api_keys),

  create: (key: string, name: string, instanceId?: string) =>
    request<ApiKeyRecord>(key, 'POST', '/api/v1/api-keys', {
      name,
      ...(instanceId ? { instance_id: instanceId } : {}),
    }),

  revoke: (key: string, id: string) =>
    request<{ status: string }>(key, 'DELETE', `/api/v1/api-keys/${encodeURIComponent(id)}`),
};

export const webhooksApi = {
  get: (key: string, instanceId: string) =>
    request<WebhookInfo>(key, 'GET', `/api/v1/instances/${encodeURIComponent(instanceId)}/webhook`),

  set: (key: string, instanceId: string, url: string, secret: string) =>
    request<WebhookInfo>(key, 'PUT', `/api/v1/instances/${encodeURIComponent(instanceId)}/webhook`, {
      url,
      // Khaali secret ka matlab hai secret hatana — ye hamesha
      // saaf taur par bheja jata hai, chhupakar nahi.
      secret,
    }),

  remove: (key: string, instanceId: string) =>
    request<WebhookInfo>(key, 'DELETE', `/api/v1/instances/${encodeURIComponent(instanceId)}/webhook`),

  test: (key: string, instanceId: string) =>
    request<{ instance_id: string; status: string }>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/webhook/test`,
    ),

  // Is instance ki webhook delivery history — status me
  // delivered/failed/pending ke saath dropped (queue bharne par
  // gira event) bhi aa sakta hai.
  deliveries: (
    key: string,
    instanceId: string,
    params: { status?: string; limit: number; offset: number },
  ) =>
    request<{ deliveries: WebhookDelivery[]; total: number }>(
      key,
      'GET',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/webhook/deliveries${queryString(params)}`,
    ),

  // Asafal/giri delivery dobara bhejo — sirf
  // failed/dropped par; asal event data na bacha ho ya webhook
  // hi na laga ho to server 409 code ke saath mana karta hai.
  replayDelivery: (key: string, instanceId: string, deliveryId: string) =>
    request<{ status: string; event_id: string }>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/webhook/deliveries/${encodeURIComponent(deliveryId)}/replay`,
    ),
};

// --- Customer message log + usage ---
// Customer apne bheje sandeshon ka record aur kul ankde yahin
// se dekhta hai; admin wala raasta isse alag hai.

export interface CustomerMessage {
  id: string;
  instance_id: string;
  instance_name: string;
  to: string;
  kind: string;
  status: string; // queued | sending | sent | failed | cancelled
  error: string | null;
  created_at: string;
  sent_at: string | null;
}

export interface UsageCounts {
  total: number;
  queued: number;
  sending: number;
  sent: number;
  failed: number;
  // Radd sandesh — purana server na bheje to undefined.
  cancelled?: number;
}

export interface UsageSummary {
  last_24h: UsageCounts;
  last_7_days: UsageCounts;
  last_30_days: UsageCounts;
  all_time: UsageCounts;
  instances: {
    instance_id: string;
    instance_name: string;
    last_30_days: UsageCounts;
  }[];
}

export const messagesApi = {
  list: (
    key: string,
    params: {
      instance_id?: string;
      status?: string;
      q?: string;
      limit: number;
      offset: number;
    },
  ) =>
    request<{ messages: CustomerMessage[]; total: number }>(
      key,
      'GET',
      `/api/v1/messages${queryString(params)}`,
    ),

  usage: (key: string) => request<UsageSummary>(key, 'GET', '/api/v1/usage'),

  // Ktaar me rakha sandesh radd karo — sirf queued
  // par; bhej chuka/nikal chuka ho to 409 message_not_cancellable.
  cancel: (key: string, id: string) =>
    request<{ id: string; status: string }>(
      key,
      'POST',
      `/api/v1/messages/${encodeURIComponent(id)}/cancel`,
    ),

  // Asafal/radd sandesh dobara ktaar me dalo — sirf
  // failed/cancelled par; warna 409 message_not_retryable.
  retry: (key: string, id: string) =>
    request<{ id: string; status: string }>(
      key,
      'POST',
      `/api/v1/messages/${encodeURIComponent(id)}/retry`,
    ),
};

// --- Session checkpoint (Charan 5) ---
// Checkpoint file passphrase se band (encrypted) hoti hai; server
// badalne par wahi file import karke number bina dobara link kiye
// chal padta hai. Passphrase bhool gaye to file bekaar hai.

export interface CheckpointExport {
  instance_id: string;
  phone: string;
  filename: string;
  data: string; // band envelope JSON ka base64
}

export const checkpointApi = {
  // Checkpoint ka band envelope base64 me bada ho sakta hai —
  // dono disha me file wali lambi seema.
  export: (key: string, instanceId: string, passphrase: string) =>
    request<CheckpointExport>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/checkpoint/export`,
      { passphrase },
      DOWNLOAD_TIMEOUT_MS,
    ),

  import: (key: string, instanceId: string, passphrase: string, data: string) =>
    request<Instance>(
      key,
      'POST',
      `/api/v1/instances/${encodeURIComponent(instanceId)}/checkpoint/import`,
      { passphrase, data },
      UPLOAD_TIMEOUT_MS,
    ),
};

// --- Login system (Charan 6 + gupt admin raasta) ---
// Customer email+password ya apni API key se. Admin login aam page
// par hai hi nahi — wo sirf gupt URL par khulta hai, aur uski API
// bhi usi gupt shabd ke neeche hai (shabd URL se aata hai, code me
// kahin likha nahi hai). Login par session token milta hai jo
// dashboard Bearer ki tarah bhejta hai; API key wala raasta customer
// ke software ke liye waisa hi hai.

export type Role = 'customer' | 'admin' | 'key';

export interface Session {
  token: string;
  role: Role;
  name: string;
  email: string;
}

export interface AuthResult {
  session_token: string;
  role: 'customer' | 'admin';
  name: string;
  email: string;
  plan?: string;
  expires_at: string;
}

const SESSION_STORAGE = 'wapix_session';

export function loadSession(): Session | null {
  try {
    const raw = localStorage.getItem(SESSION_STORAGE);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Session & { adminPath?: string };
    if (!parsed || !parsed.token) return null;
    // Purane save me gupt raasta pada ho to use phenk do —
    // wo localStorage me rehna hi nahi chahiye.
    const { adminPath: _purana, ...session } = parsed;
    return session;
  } catch {
    return null;
  }
}

export function saveSession(session: Session | null): void {
  if (session) {
    const { token, role, name, email } = session;
    localStorage.setItem(SESSION_STORAGE, JSON.stringify({ token, role, name, email }));
  } else {
    localStorage.removeItem(SESSION_STORAGE);
  }
}

async function authRequest<T>(path: string, body?: unknown): Promise<T> {
  return withTimeout(REQUEST_TIMEOUT_MS, async (signal) => {
    const res = await fetch(path, {
      method: 'POST',
      headers: { ...langHeader(), ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}) },
      body: body !== undefined ? JSON.stringify(body) : undefined,
      signal,
    });
    const data: unknown = await res.json().catch(() => null);
    // Status saath rakho — session jaanch sirf asal 401 par
    // logout karti hai, network/5xx/timeout par nahi.
    if (!res.ok) throw serverError(data, res.status);
    return data as T;
  });
}

export const authApi = {
  signup: (name: string, email: string, password: string) =>
    authRequest<AuthResult>('/api/v1/auth/signup', { name, email, password }),

  login: (email: string, password: string) =>
    authRequest<AuthResult>('/api/v1/auth/login', { email, password }),

  // Aam page par customer API key jaanch — admin key yahan server
  // saaf mana kar deta hai.
  keyLogin: (key: string) =>
    authRequest<{ role: 'customer'; name: string; plan?: string }>('/api/v1/auth/key', { key }),

  // Ye dono sirf gupt URL wale page se bulaye jaate hain; seg wahi
  // gupt shabd hai jo URL me hai.
  adminLogin: (seg: string, email: string, password: string) =>
    authRequest<AuthResult>(`/api/v1/${encodeURIComponent(seg)}/auth/login`, { email, password }),

  adminKeyLogin: (seg: string, key: string) =>
    authRequest<{ role: 'admin'; name: string }>(
      `/api/v1/${encodeURIComponent(seg)}/auth/key`,
      { key },
    ),

  // Logout server ko khabar bhar hai — atke to UI ko roke nahi,
  // isliye chhoti seema aur galti chup-chaap nigal lete hain.
  logout: (token: string) =>
    withTimeout(10_000, (signal) =>
      fetch('/api/v1/auth/logout', {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}`, ...langHeader() },
        signal,
      }),
    ).catch(() => undefined),

  // Customer apna password khud badalta hai — sirf asal dashboard
  // session chalega, API key nahi (server jaanchta hai).
  changePassword: (
    token: string,
    currentPassword: string,
    newPassword: string,
    revokeApiKeys: boolean,
  ) =>
    request<{ status: string; sessions_revoked: number; api_keys_revoked: number }>(
      token,
      'POST',
      '/api/v1/auth/change-password',
      {
        current_password: currentPassword,
        new_password: newPassword,
        revoke_api_keys: revokeApiKeys,
      },
    ),

  me: (token: string) =>
    request<{ role: 'customer' | 'admin'; name: string; plan?: string }>(
      token,
      'GET',
      '/api/v1/auth/me',
    ),

  // Customer apna naam badalta hai — asal dashboard
  // session par; jawab me naya naam aa sakta hai.
  updateProfile: (token: string, name: string) =>
    request<{ name?: string }>(token, 'PATCH', '/api/v1/auth/profile', { name }),

  // Grahak ki apni profile photo — wahi vyavastha jo instance
  // ki photo ki hai; sirf asal dashboard session chalega.
  fetchMyProfilePhoto: (token: string) => fetchPhotoBlob(token, '/api/v1/auth/profile/photo'),

  uploadMyProfilePhoto: (token: string, file: File) =>
    requestForm<ProfilePhotoResult>(token, '/api/v1/auth/profile/photo', photoForm(file)),

  removeMyProfilePhoto: (token: string) =>
    request<ProfilePhotoResult>(token, 'DELETE', '/api/v1/auth/profile/photo'),
};

// Bina login wali seva-sthiti — login page signup band /
// maintenance pehle se dikha sake. Ye fail ho to page aam roop se
// chalta hai, isliye bulane wala galti nigal leta hai.
export interface PublicStatus {
  signup_enabled: boolean;
  maintenance_mode: boolean;
  // Google button tabhi dikhe jab server par laga ho.
  google_enabled?: boolean;
}

export const publicStatusApi = {
  get: (): Promise<PublicStatus> =>
    withTimeout(REQUEST_TIMEOUT_MS, async (signal) => {
      const res = await fetch('/api/v1/public/status', {
        headers: { ...langHeader() },
        signal,
      });
      const data: unknown = await res.json().catch(() => null);
      if (!res.ok) throw serverError(data, res.status);
      const obj = (data ?? {}) as Partial<PublicStatus>;
      return {
        signup_enabled: obj.signup_enabled !== false,
        maintenance_mode: obj.maintenance_mode === true,
        google_enabled: obj.google_enabled === true,
      };
    }),
};

// --- Special Features: batch bhejna + opt-out ---
// Ek instance se kai logo ko dheere-dheere, typing/delay ke saath
// sandesh bhejne wala batch. Jawab ke aakar contract ke hisaab se
// hain; suchi kabhi {batches:[...]} kabhi seedhi array aa sakti
// hai, isliye dono aakar yahin sambhal liye jaate hain taaki page
// ko farak na pade.

export type BatchPreset = 'safe' | 'normal' | 'fast' | '';

export interface BatchQuietHours {
  enabled: boolean;
  start_hour: number; // 0-23, is ghante se shanti shuru
  end_hour: number; // 0-23, is ghante par shanti khatm
  timezone: string; // IANA naam, jaise Asia/Kolkata
}

export interface BatchSequenceStep {
  type: 'text' | 'media';
  text: string; // text kadam ka paath; media kadam par caption
  media_url: string; // media kadam ka URL; text kadam par khaali
  gap_seconds: number; // is kadam ke baad ka viram
}

export type BatchKind =
  | 'text'
  | 'poll'
  | 'voice'
  | 'location'
  | 'contact'
  | 'sticker'
  | 'status';

export interface BatchPoll {
  question: string;
  options: string[];
}

export interface BatchLocation {
  lat: number;
  lng: number;
  name: string;
  address: string;
}

export interface BatchContactCard {
  name: string;
  phone: string;
}

export interface BatchStatusPost {
  type: 'text' | 'image' | 'video';
  text: string;
  media_url: string;
}

export interface BatchRepeat {
  every: '' | 'daily' | 'weekly' | 'monthly';
  time: string; // HH:mm, every khaali ho to band
  timezone?: string; // browser ka samay-kshetra, taaki 10:00 matlab grahak ka 10:00
}

export interface BatchFollowup {
  after_days: number; // 0 = follow-up band
  messages: string[];
}

export interface BatchLanguageMessages {
  en: string;
  hi: string;
  zh: string;
}

export interface BatchSettings {
  typing_seconds: number;
  delay_min_seconds: number;
  delay_max_seconds: number;
  batch_size: number;
  rest_seconds: number;
  check_numbers: boolean;
  dedupe: boolean;
  // Neeche wale saare vaikalpik hain; khaali/0 ka matlab band.
  // scheduled_at ISO samay hai (khaali = abhi shuru karo),
  // instance_ids number-rotation ka samooh hai (pehla wahi
  // instance jisse batch bana), links template me {{link}}
  // bankar bharte hain.
  preset: BatchPreset;
  scheduled_at: string;
  quiet_hours: BatchQuietHours;
  hourly_limit: number;
  daily_limit: number;
  instance_ids: string[];
  media_urls: string[];
  links: string[];
  sequence: BatchSequenceStep[];
  auto_delete_seconds: number;
  retry_count: number;
  retry_delay_seconds: number;
  auto_stop_fail_percent: number;
  auto_stop_min_sent: number;
  // kind tay karta hai kya jayega; usi kind ke hisse
  // bhare jaate hain, baaki khaali rehte hain. group_mentions /
  // name_image / link_preview / ab_test / require_approval
  // switch hain; recipient_limit_days/count ek-aadmi seema hai
  // (0 = band); preset_name save kiye preset ka naam hai.
  kind: BatchKind;
  poll: BatchPoll;
  voice_url: string;
  location: BatchLocation;
  contact: BatchContactCard;
  sticker_url: string;
  status: BatchStatusPost;
  group_mentions: boolean;
  language_messages: BatchLanguageMessages;
  name_image: boolean;
  link_preview: boolean;
  segment_label: string;
  repeat: BatchRepeat;
  followup: BatchFollowup;
  ab_test: boolean;
  preset_name: string;
  recipient_limit_days: number;
  recipient_limit_count: number;
  require_approval: boolean;
}

// Save kiya preset — naam + sandesh + settings; server
// naam ko name ya preset_name, kisi bhi naam se bhej sakta hai,
// normalizePreset dono ko yahin seedha kar deta hai.
export interface SavedBatchPreset {
  id?: string;
  name: string;
  messages: string[];
  settings: Partial<BatchSettings>;
  created_at?: string | null;
}

export interface BatchClick {
  id?: string;
  phone?: string;
  name?: string;
  link: string;
  count: number;
  variant?: string;
  clicked_at?: string | null;
}

export interface BatchAuditEntry {
  id?: string;
  actor: string;
  action: string;
  detail: string;
  created_at?: string | null;
}

export interface BatchPollResult {
  option: string;
  count: number;
}

export interface BatchVariantResult {
  variant: string;
  sent?: number;
  failed?: number;
  clicks?: number;
  replies?: number;
  total?: number;
}

export interface BatchRecipientInput {
  phone: string;
  name: string;
  vars: Record<string, string>;
}

export interface BatchRecipient {
  id?: string;
  phone: string;
  name?: string;
  vars?: Record<string, string>;
  status: string; // pending | sent | failed | skipped | ...
  // A/B test me is paane wale ko kaun sa variant gaya (A/B).
  variant?: string | null;
  error?: string | null;
  sent_at?: string | null;
  updated_at?: string | null;
}

export interface Batch {
  id: string;
  instance_id?: string;
  name?: string;
  status: string; // queued | running | paused | completed | cancelled | failed
  total: number;
  sent: number;
  failed: number;
  skipped: number;
  pending: number;
  estimate_seconds?: number | null;
  // Nirdharit batch ka shuru-samay aur ruke batch ka
  // karan — upar ke star par bhi aa sakta hai, settings ke
  // andar bhi; normalizeBatch dono ko yahin seedha kar deta hai.
  scheduled_at?: string | null;
  stop_reason?: string | null;
  settings?: Partial<BatchSettings> | null;
  messages?: string[];
  // Report: poll ke vote aur A/B variant ke ankde —
  // server inhe upar ke star par bhejta hai; aakar array ya
  // naam->ginti wala object, dono normalizeBatch sambhalta hai.
  poll_results?: BatchPollResult[];
  variant_results?: BatchVariantResult[];
  approved_at?: string | null;
  approval_status?: string | null;
  recipients?: BatchRecipient[];
  created_at?: string | null;
  updated_at?: string | null;
}

export interface Optout {
  id?: string;
  phone: string;
  reason?: string | null;
  created_at?: string | null;
}

function asArray<T>(data: unknown, field: string): T[] {
  if (Array.isArray(data)) return data as T[];
  if (data && typeof data === 'object') {
    const value = (data as Record<string, unknown>)[field];
    if (Array.isArray(value)) return value as T[];
  }
  return [];
}

// Poll natija do aakar me aa sakta hai: [{option, count}] ya
// {option: count}. Dono ko ek suchi me badal do.
function normalizePollResults(value: unknown): BatchPollResult[] {
  if (Array.isArray(value)) {
    return value
      .map((item) => {
        if (!item || typeof item !== 'object') return null;
        const o = item as Record<string, unknown>;
        const option = String(o.option ?? o.label ?? o.text ?? o.name ?? '');
        const count = Number(o.count ?? o.votes ?? o.total ?? 0);
        return option ? { option, count: Number.isFinite(count) ? count : 0 } : null;
      })
      .filter((x): x is BatchPollResult => x !== null);
  }
  if (value && typeof value === 'object') {
    return Object.entries(value as Record<string, unknown>).map(([option, count]) => ({
      option,
      count: Number.isFinite(Number(count)) ? Number(count) : 0,
    }));
  }
  return [];
}

// A/B natija bhi array ([{variant, sent, clicks...}]) ya
// {A: {...}, B: {...}} aakar me aa sakta hai.
function normalizeVariantResults(value: unknown): BatchVariantResult[] {
  const num = (v: unknown): number | undefined => {
    const n = Number(v);
    return v !== undefined && v !== null && Number.isFinite(n) ? n : undefined;
  };
  const fromObj = (variant: string, o: Record<string, unknown>): BatchVariantResult => ({
    variant,
    sent: num(o.sent),
    failed: num(o.failed),
    clicks: num(o.clicks ?? o.click_count),
    replies: num(o.replies ?? o.reply_count),
    total: num(o.total),
  });
  if (Array.isArray(value)) {
    return value
      .map((item) => {
        if (!item || typeof item !== 'object') return null;
        const o = item as Record<string, unknown>;
        const variant = String(o.variant ?? o.name ?? o.label ?? '');
        return variant ? fromObj(variant, o) : null;
      })
      .filter((x): x is BatchVariantResult => x !== null);
  }
  if (value && typeof value === 'object') {
    return Object.entries(value as Record<string, unknown>)
      .filter(([, v]) => v && typeof v === 'object')
      .map(([variant, v]) => fromObj(variant, v as Record<string, unknown>));
  }
  return [];
}

function normalizePreset(raw: unknown): SavedBatchPreset | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  const name = String(o.name ?? o.preset_name ?? o.title ?? '').trim();
  if (!name) return null;
  const settings =
    o.settings && typeof o.settings === 'object'
      ? (o.settings as Partial<BatchSettings>)
      : {};
  return {
    id: typeof o.id === 'string' ? o.id : undefined,
    name,
    messages: Array.isArray(o.messages)
      ? o.messages.filter((m): m is string => typeof m === 'string')
      : [],
    settings,
    created_at: typeof o.created_at === 'string' ? o.created_at : null,
  };
}

// Jawab ke kuchh field ke doosre sambhav naam bhi yahin seedhe
// kar lo (recipients/report, name/title, phone/number) — page
// ko ek hi aakar mile.
function normalizeBatch(raw: Batch): Batch {
  if (!raw || typeof raw !== 'object') return raw;
  const obj = raw as unknown as Record<string, unknown>;
  const recipients =
    (Array.isArray(obj.recipients) ? obj.recipients : undefined) ??
    (Array.isArray(obj.report) ? obj.report : undefined) ??
    (Array.isArray(obj.items) ? obj.items : undefined);
  const settings = (obj.settings ?? null) as Partial<BatchSettings> | null;
  const firstText = (...values: unknown[]): string | undefined => {
    for (const value of values) {
      if (typeof value === 'string' && value.trim()) return value;
    }
    return undefined;
  };
  const pollResults = normalizePollResults(obj.poll_results ?? obj.pollResults);
  const variantResults = normalizeVariantResults(
    obj.variant_results ?? obj.ab_results ?? obj.variants ?? obj.variantResults,
  );
  return {
    ...raw,
    name: raw.name ?? (typeof obj.title === 'string' ? obj.title : undefined),
    poll_results: pollResults.length > 0 ? pollResults : raw.poll_results,
    variant_results: variantResults.length > 0 ? variantResults : raw.variant_results,
    approved_at:
      firstText(obj.approved_at, obj.approvedAt) ?? raw.approved_at ?? null,
    approval_status:
      firstText(obj.approval_status, obj.approvalStatus) ?? raw.approval_status ?? null,
    recipients: recipients as BatchRecipient[] | undefined,
    scheduled_at:
      firstText(obj.scheduled_at, settings?.scheduled_at) ?? raw.scheduled_at ?? null,
    stop_reason:
      firstText(
        obj.stop_reason,
        obj.stopped_reason,
        obj.auto_stop_reason,
        obj.status_reason,
        obj.reason,
        obj.error,
      ) ?? null,
  };
}

export const batchApi = {
  create: (
    key: string,
    body: {
      instance_id: string;
      name: string;
      recipients: BatchRecipientInput[];
      messages: string[];
      settings: BatchSettings;
    },
  ) => request<Batch>(key, 'POST', '/api/v1/batches', body).then(normalizeBatch),

  list: (key: string) =>
    request<unknown>(key, 'GET', '/api/v1/batches').then((d) =>
      asArray<Batch>(d, 'batches').map(normalizeBatch),
    ),

  get: (key: string, id: string) =>
    request<Batch>(key, 'GET', `/api/v1/batches/${encodeURIComponent(id)}`).then(
      normalizeBatch,
    ),

  pause: (key: string, id: string) =>
    request<Batch>(key, 'POST', `/api/v1/batches/${encodeURIComponent(id)}/pause`).then(
      normalizeBatch,
    ),

  resume: (key: string, id: string) =>
    request<Batch>(key, 'POST', `/api/v1/batches/${encodeURIComponent(id)}/resume`).then(
      normalizeBatch,
    ),

  cancel: (key: string, id: string) =>
    request<Batch>(key, 'POST', `/api/v1/batches/${encodeURIComponent(id)}/cancel`).then(
      normalizeBatch,
    ),

  estimate: (key: string, count: number, settings: BatchSettings) =>
    request<{ estimate_seconds: number }>(key, 'POST', '/api/v1/batches/estimate', {
      count,
      settings,
    }),

  test: (key: string, instanceId: string, phone: string, message: string) =>
    request<unknown>(key, 'POST', '/api/v1/batches/test', {
      instance_id: instanceId,
      phone,
      message,
    }),

  // Batch ki copy: wahi paane wale, sandesh aur
  // settings ke saath naya batch banta hai.
  copy: (key: string, id: string) =>
    request<Batch>(key, 'POST', `/api/v1/batches/${encodeURIComponent(id)}/copy`).then(
      normalizeBatch,
    ),

  // Chalte batch me badlav — sirf pending paane walon par
  // lagu hota hai; poora settings bheja jata hai taaki server
  // aadhe settings se baaki maan na mita de.
  update: (
    key: string,
    id: string,
    body: { name?: string; messages?: string[]; settings?: BatchSettings },
  ) =>
    request<Batch>(key, 'PATCH', `/api/v1/batches/${encodeURIComponent(id)}`, body).then(
      normalizeBatch,
    ),

  // Manzoori ki prateeksha wala batch chalu karo.
  approve: (key: string, id: string) =>
    request<Batch>(key, 'POST', `/api/v1/batches/${encodeURIComponent(id)}/approve`).then(
      normalizeBatch,
    ),

  // Report CSV file hai, JSON nahi — auth header ke saath blob
  // lekar browser me download karwana hoga (lambi samay-seema).
  downloadReportCsv: async (
    key: string,
    id: string,
  ): Promise<{ blob: Blob; filename: string }> => {
    const path = `/api/v1/batches/${encodeURIComponent(id)}/report.csv`;
    return withTimeout(DOWNLOAD_TIMEOUT_MS, async (signal) => {
      const res = await fetch(path, {
        headers: { Authorization: `Bearer ${key}`, ...langHeader(), ...adminPathHeader() },
        signal,
      });
      if (!res.ok) {
        const data: unknown = await res.json().catch(() => null);
        throw serverError(data, res.status);
      }
      const disposition = res.headers.get('Content-Disposition') ?? '';
      const match = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(disposition);
      const filename = match ? decodeURIComponent(match[1]) : `batch-${id}-report.csv`;
      return { blob: await res.blob(), filename };
    });
  },

  // Link click report — suchi seedhi array ya {clicks:[...]}
  // aakar me aa sakti hai; har pankti ke field ke doosre naam
  // bhi yahin seedhe ho jaate hain.
  clicks: (key: string, id: string) =>
    request<unknown>(key, 'GET', `/api/v1/batches/${encodeURIComponent(id)}/clicks`).then(
      (d) => {
        const rows = asArray<Record<string, unknown>>(d, 'clicks');
        const total =
          d && typeof d === 'object'
            ? Number((d as Record<string, unknown>).total_clicks ??
                (d as Record<string, unknown>).total)
            : NaN;
        const clicks: BatchClick[] = rows.map((o) => ({
          id: typeof o.id === 'string' ? o.id : undefined,
          phone: typeof (o.phone ?? o.number) === 'string' ? String(o.phone ?? o.number) : undefined,
          name: typeof o.name === 'string' ? o.name : undefined,
          link: String(o.link ?? o.url ?? o.href ?? ''),
          count: Number.isFinite(Number(o.count ?? o.clicks ?? 1))
            ? Number(o.count ?? o.clicks ?? 1)
            : 1,
          variant: typeof o.variant === 'string' ? o.variant : undefined,
          clicked_at:
            typeof (o.clicked_at ?? o.created_at ?? o.at) === 'string'
              ? String(o.clicked_at ?? o.created_at ?? o.at)
              : null,
        }));
        return {
          clicks,
          total: Number.isFinite(total)
            ? total
            : clicks.reduce((sum, c) => sum + c.count, 0),
        };
      },
    ),

  // Batch ka itihaas (audit) — entries/audit/logs, teeno naam
  // sambhal liye jaate hain.
  audit: (key: string, id: string) =>
    request<unknown>(key, 'GET', `/api/v1/batches/${encodeURIComponent(id)}/audit`).then(
      (d) => {
        const rows =
          asArray<Record<string, unknown>>(d, 'entries').length > 0
            ? asArray<Record<string, unknown>>(d, 'entries')
            : asArray<Record<string, unknown>>(d, 'audit').length > 0
              ? asArray<Record<string, unknown>>(d, 'audit')
              : asArray<Record<string, unknown>>(d, 'logs');
        const entries: BatchAuditEntry[] = rows.map((o) => ({
          id: typeof o.id === 'string' ? o.id : undefined,
          actor: String(o.actor ?? o.by ?? o.user ?? ''),
          action: String(o.action ?? o.event ?? o.type ?? ''),
          detail: String(o.detail ?? o.description ?? o.message ?? o.target ?? ''),
          created_at:
            typeof (o.created_at ?? o.at ?? o.time) === 'string'
              ? String(o.created_at ?? o.at ?? o.time)
              : null,
        }));
        return entries;
      },
    ),

  // Save kiye preset — suchi, save aur hatana.
  listPresets: (key: string) =>
    request<unknown>(key, 'GET', '/api/v1/batch-presets').then((d) =>
      asArray<unknown>(d, 'presets')
        .map(normalizePreset)
        .filter((x): x is SavedBatchPreset => x !== null),
    ),

  savePreset: (
    key: string,
    body: { name: string; messages: string[]; settings: BatchSettings },
  ) =>
    request<unknown>(key, 'POST', '/api/v1/batch-presets', {
      name: body.name,
      preset_name: body.name,
      messages: body.messages,
      settings: { ...body.settings, preset_name: body.name },
    }).then((d) => normalizePreset(d) ?? { name: body.name, messages: body.messages, settings: body.settings }),

  // Hatana: pehle /batch-presets/{id-ya-naam}; server raasta
  // collection par body wala rakhe to 404/405 par wahi aazmao.
  deletePreset: async (key: string, preset: SavedBatchPreset): Promise<unknown> => {
    const target = preset.id || preset.name;
    try {
      return await request<unknown>(
        key,
        'DELETE',
        `/api/v1/batch-presets/${encodeURIComponent(target)}`,
      );
    } catch (e) {
      const status = (e as ApiError)?.status;
      if (status !== 404 && status !== 405) throw e;
      return request<unknown>(key, 'DELETE', '/api/v1/batch-presets', {
        id: preset.id,
        name: preset.name,
        preset_name: preset.name,
      });
    }
  },
};

export const optoutApi = {
  list: (key: string) =>
    request<unknown>(key, 'GET', '/api/v1/optouts').then((d) =>
      asArray<Optout & { number?: string }>(d, 'optouts').map((o) => ({
        ...o,
        phone: o.phone ?? o.number ?? '',
      })),
    ),

  add: (key: string, phone: string) =>
    request<Optout>(key, 'POST', '/api/v1/optouts', { phone }),

  // Hatana: pehle collection par body ke saath (contract wahi
  // dikhata hai); server raasta /optouts/{phone} wala rakhe to
  // 404/405 par wahi doosra raasta aazma lete hain.
  remove: async (key: string, phone: string): Promise<unknown> => {
    try {
      return await request<unknown>(key, 'DELETE', '/api/v1/optouts', { phone });
    } catch (e) {
      const status = (e as ApiError)?.status;
      if (status !== 404 && status !== 405) throw e;
      return request<unknown>(key, 'DELETE', `/api/v1/optouts/${encodeURIComponent(phone)}`);
    }
  },
};
