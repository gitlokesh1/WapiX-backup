import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  App,
  Button,
  Card,
  Checkbox,
  Collapse,
  DatePicker,
  Dropdown,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Progress,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tabs,
  Typography,
  Upload,
} from 'antd';
import {
  ArrowDownOutlined,
  CheckCircleOutlined,
  CopyOutlined,
  DownloadOutlined,
  EditOutlined,
  EllipsisOutlined,
  HistoryOutlined,
  LinkOutlined,
  ArrowUpOutlined,
  DeleteOutlined,
  EyeOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SendOutlined,
  StopOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import dayjs from 'dayjs';
import {
  api,
  batchApi,
  optoutApi,
  type ApiError,
  type Batch,
  type BatchAuditEntry,
  type BatchClick,
  type BatchRecipient,
  type BatchPreset,
  type BatchRecipientInput,
  type BatchSequenceStep,
  type BatchSettings,
  type Instance,
  type Optout,
  type SavedBatchPreset,
} from '../api';
import {
  AdvancedOptionsCard,
  BatchAuditPanel,
  BatchResults,
  EditBatchModal,
  KIND_LABEL,
  LinkClicksPanel,
  MessageKindCard,
  SavePresetControl,
  SavedPresetsCard,
  cleanExtraBatchSettings,
  defaultExtraBatchSettings,
  mergeBatchSettings,
  validateExtraBatchSettings,
} from './BatchExtras';
import { serverCodeKey, serverErrorKey, useI18n, type MessageKey, type Translate } from '../i18n';
import { Field, InstanceBar, RiskTag, StateTag, StatusTag, TABLE_PAGINATION, useIsPhone } from '../ui';

// Special Features — ek instance se kai logo ko
// batch me sandesh: gati preset, typing, yaadricchhik antar,
// daur + aaram, number jaanch, dohraav hatana, ghumte template,
// nirdharit samay, shant ghante, ghanta/din seema, number/media/
// link rotation, kadam-kram, auto-delete, retry aur auto-stop.
// Saath me live report (polling) aur opt-out suchi. Sirf unhi ko
// sandesh jaye jinhone anumati di ho; opt-out hamesha chhoot-te hain.

const ACTIVE_STATUSES = new Set(['scheduled', 'queued', 'pending', 'running', 'sending']);
// Manzoori ki prateeksha — batch ruka hai, polling ki zaroorat
// nahi, par suchi me approve button dikhna chahiye.
const APPROVAL_STATUSES = new Set([
  'awaiting_approval',
  'pending_approval',
  'approval_pending',
  'waiting_approval',
]);
const TERMINAL_STATUSES = new Set(['completed', 'cancelled', 'failed', 'done', 'stopped', 'auto_stopped']);

function normalizeStatus(status: string): string {
  return (status || '').trim().toLowerCase().replace(/[\s-]+/g, '_');
}

const BATCH_STATUS: Record<string, { color: string; label: MessageKey }> = {
  scheduled: { color: 'blue', label: 'sf.status.scheduled' },
  awaiting_approval: { color: 'gold', label: 'sf.status.awaitingApproval' },
  pending_approval: { color: 'gold', label: 'sf.status.awaitingApproval' },
  approval_pending: { color: 'gold', label: 'sf.status.awaitingApproval' },
  waiting_approval: { color: 'gold', label: 'sf.status.awaitingApproval' },
  stopped: { color: 'orange', label: 'sf.status.stopped' },
  auto_stopped: { color: 'orange', label: 'sf.status.autoStopped' },
  queued: { color: 'gold', label: 'sf.status.queued' },
  pending: { color: 'gold', label: 'sf.status.pending' },
  running: { color: 'processing', label: 'sf.status.running' },
  sending: { color: 'processing', label: 'sf.status.sending' },
  paused: { color: 'orange', label: 'sf.status.paused' },
  completed: { color: 'success', label: 'sf.status.completed' },
  done: { color: 'success', label: 'sf.status.completed' },
  cancelled: { color: 'default', label: 'sf.status.cancelled' },
  failed: { color: 'error', label: 'sf.status.failed' },
};

const RECIPIENT_STATUS: Record<string, { color: string; label: MessageKey }> = {
  pending: { color: 'gold', label: 'sf.rstatus.pending' },
  queued: { color: 'gold', label: 'sf.rstatus.queued' },
  sending: { color: 'processing', label: 'sf.rstatus.sending' },
  sent: { color: 'success', label: 'sf.rstatus.sent' },
  delivered: { color: 'success', label: 'sf.rstatus.sent' },
  failed: { color: 'error', label: 'sf.rstatus.failed' },
  skipped: { color: 'default', label: 'sf.rstatus.skipped' },
  opted_out: { color: 'default', label: 'sf.rstatus.optedOut' },
  optout: { color: 'default', label: 'sf.rstatus.optedOut' },
  not_on_whatsapp: { color: 'orange', label: 'sf.rstatus.notOnWhatsApp' },
  no_whatsapp: { color: 'orange', label: 'sf.rstatus.notOnWhatsApp' },
  invalid_number: { color: 'orange', label: 'sf.rstatus.notOnWhatsApp' },
  duplicate: { color: 'default', label: 'sf.rstatus.duplicate' },
  cancelled: { color: 'default', label: 'sf.rstatus.cancelled' },
};

// Gati preset — dabate hi typing/antar/daur/aaram bhar jata hai;
// koi maan haath se badlo to preset custom ('') ho jata hai.
const PRESETS: Record<
  Exclude<BatchPreset, ''>,
  Pick<
    BatchSettings,
    'typing_seconds' | 'delay_min_seconds' | 'delay_max_seconds' | 'batch_size' | 'rest_seconds'
  >
> = {
  safe: { typing_seconds: 5, delay_min_seconds: 20, delay_max_seconds: 45, batch_size: 10, rest_seconds: 300 },
  normal: { typing_seconds: 3, delay_min_seconds: 5, delay_max_seconds: 15, batch_size: 20, rest_seconds: 60 },
  fast: { typing_seconds: 1, delay_min_seconds: 2, delay_max_seconds: 5, batch_size: 50, rest_seconds: 30 },
};

function browserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Kolkata';
  } catch {
    return 'Asia/Kolkata';
  }
}

// Shant ghanton ke liye aam samay-kshetra; browser wala hamesha
// suchi me rehta hai taaki chunav kabhi gayab na dikhe.
const TIMEZONES = [
  'Asia/Kolkata', 'Asia/Dhaka', 'Asia/Karachi', 'Asia/Dubai', 'Asia/Singapore',
  'Asia/Shanghai', 'Asia/Tokyo', 'Europe/London', 'Europe/Berlin',
  'America/New_York', 'America/Chicago', 'America/Denver', 'America/Los_Angeles',
  'America/Sao_Paulo', 'Africa/Lagos', 'Australia/Sydney', 'UTC',
];

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value.trim());
    return url.protocol === 'http:' || url.protocol === 'https:';
  } catch {
    return false;
  }
}

function formatDuration(t: Translate, seconds: number): string {
  const total = Math.max(0, Math.round(seconds));
  if (total < 60) return t('sf.duration.seconds', { s: total });
  const minutes = Math.round(total / 60);
  if (minutes < 60) return t('sf.duration.minutes', { m: minutes });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t('sf.duration.hoursMinutes', { h: hours, m: minutes % 60 });
  return t('sf.duration.daysHours', { d: Math.floor(hours / 24), h: hours % 24 });
}

// Server estimate na mile to yahi sthaniya andaza dikhta hai —
// typing + ausat antar har sandesh par, har daur ke baad aaram.
function localEstimate(count: number, s: BatchSettings): number {
  if (count <= 0) return 0;
  const avgDelay = (s.delay_min_seconds + s.delay_max_seconds) / 2;
  // Kram ho to har kadam ki typing + uska gap har paane wale par.
  const per =
    s.sequence.length > 0
      ? s.sequence.reduce((sum, step) => sum + s.typing_seconds + step.gap_seconds, avgDelay)
      : s.typing_seconds + avgDelay;
  const rests = s.batch_size > 0 ? Math.floor((count - 1) / s.batch_size) : 0;
  // Number rotation me kaam banta hai, isliye samay bhi bant-ta hai.
  const pool = Math.max(1, s.instance_ids.length);
  let seconds = (count * per + rests * s.rest_seconds) / pool;
  // Ghanta/din seema samay ko utna kheench sakti hai.
  if (s.hourly_limit > 0) {
    seconds = Math.max(seconds, (Math.ceil(count / s.hourly_limit) - 1) * 3600);
  }
  if (s.daily_limit > 0) {
    seconds = Math.max(seconds, (Math.ceil(count / s.daily_limit) - 1) * 86400);
  }
  return Math.round(seconds);
}

function normalizePhone(raw: string): string {
  let digits = (raw || '').replace(/\D/g, '');
  if (digits.startsWith('00')) digits = digits.slice(2);
  return digits;
}

function isValidPhone(digits: string): boolean {
  return digits.length >= 7 && digits.length <= 15;
}

// Ek pankti ko delimiter se todo — uddharan chinh (quotes) ke
// andar wala delimiter nahi toot-ta, taaki "Patnaik, Ramesh"
// jaisa naam bhi sahi rahe.
function splitRow(line: string, delimiter: string): string[] {
  const cells: string[] = [];
  let cell = '';
  let quoted = false;
  for (let i = 0; i < line.length; i += 1) {
    const ch = line[i];
    if (quoted) {
      if (ch === '"') {
        if (line[i + 1] === '"') {
          cell += '"';
          i += 1;
        } else {
          quoted = false;
        }
      } else {
        cell += ch;
      }
    } else if (ch === '"') {
      quoted = true;
    } else if (ch === delimiter) {
      cells.push(cell.trim());
      cell = '';
    } else {
      cell += ch;
    }
  }
  cells.push(cell.trim());
  return cells;
}

interface ParsedRecipients {
  recipients: BatchRecipientInput[];
  invalid: number;
  duplicates: number;
}

// Paste/CSV dono ek hi raaste se: phone,name,extra column.
// Header pankti ho (phone,name,city) to column usi naam se vars
// bante hain; bina header ke teesra column {{city}} banta hai.
function parseRecipients(text: string): ParsedRecipients {
  const lines = text.split(/\r?\n/).filter((line) => line.trim() !== '');
  if (lines.length === 0) return { recipients: [], invalid: 0, duplicates: 0 };

  const first = lines[0];
  const delimiter = ['\t', ';', ',']
    .map((d) => ({ d, n: first.split(d).length - 1 }))
    .sort((a, b) => b.n - a.n)[0];
  const hasDelimiter = delimiter.n > 0;

  const rows = lines.map((line) => {
    if (hasDelimiter) return splitRow(line, delimiter.d);
    const parts = line.trim().split(/\s+/);
    return parts.length > 1 ? [parts[0], parts.slice(1).join(' ')] : parts;
  });

  const headerWords = new Set([
    'phone', 'mobile', 'number', 'whatsapp', 'contact', 'name', 'city',
  ]);
  const firstCells = rows[0].map((c) => c.toLowerCase().replace(/[^a-z]/g, ''));
  const isHeader =
    firstCells.some((c) => headerWords.has(c)) &&
    !isValidPhone(normalizePhone(rows[0][0] ?? ''));

  let phoneIdx = 0;
  let nameIdx = 1;
  let varCols: { idx: number; key: string }[] = [];
  let startRow = 0;
  if (isHeader) {
    startRow = 1;
    phoneIdx = Math.max(
      0,
      firstCells.findIndex((c) =>
        ['phone', 'mobile', 'number', 'whatsapp', 'contact'].includes(c),
      ),
    );
    nameIdx = firstCells.indexOf('name');
    varCols = rows[0]
      .map((cell, idx) => ({ idx, key: cell.trim().replace(/\s+/g, '_') }))
      .filter(({ idx, key }) => idx !== phoneIdx && idx !== nameIdx && key !== '');
  }

  const recipients: BatchRecipientInput[] = [];
  const seen = new Set<string>();
  let invalid = 0;
  let duplicates = 0;
  for (let r = startRow; r < rows.length; r += 1) {
    const cells = rows[r];
    const phone = normalizePhone(cells[phoneIdx] ?? '');
    if (!isValidPhone(phone)) {
      invalid += 1;
      continue;
    }
    if (seen.has(phone)) duplicates += 1;
    seen.add(phone);
    const vars: Record<string, string> = {};
    if (isHeader) {
      for (const { idx, key } of varCols) {
        if (cells[idx]) vars[key] = cells[idx];
      }
    } else {
      cells.forEach((cell, idx) => {
        if (idx < 2 || !cell) return;
        vars[idx === 2 ? 'city' : `extra${idx - 1}`] = cell;
      });
    }
    recipients.push({
      phone,
      name: nameIdx >= 0 ? (cells[nameIdx] ?? '').trim() : '',
      vars,
    });
  }
  return { recipients, invalid, duplicates };
}

// {{name}} / {{city}} / {{phone}} bharo. Jhalak me na mila char
// waisa hi dikhta hai (graahak ko dikhe ki kuchh choot raha hai);
// test sandesh me khaali ho jata hai.
function renderTemplate(
  template: string,
  recipient: BatchRecipientInput | null,
  blankMissing = false,
  link?: string,
): string {
  const values = new Map<string, string>();
  if (link) values.set('link', link);
  if (recipient) {
    values.set('name', recipient.name);
    values.set('phone', recipient.phone);
    for (const [k, v] of Object.entries(recipient.vars)) values.set(k.toLowerCase(), v);
  }
  return template.replace(/\{\{\s*([\w.-]+)\s*\}\}/g, (whole, key: string) => {
    const value = values.get(key.toLowerCase());
    if (value !== undefined && value !== '') return value;
    return blankMissing ? '' : whole;
  });
}

export default function SpecialFeaturesPage({
  apiKey,
  instance,
  readOnly,
  onBack,
}: {
  apiKey: string;
  instance: Instance;
  readOnly: boolean;
  onBack: () => void;
}) {
  const { t, formatDateTime } = useI18n();
  const { message, modal } = App.useApp();
  const isPhone = useIsPhone();

  const errText = useCallback(
    (e: unknown, fallback: MessageKey): string => {
      const codeKey = serverCodeKey((e as ApiError)?.code);
      if (codeKey) return t(codeKey);
      if (e instanceof Error && e.message) {
        const k = serverErrorKey(e.message);
        return k ? t(k) : e.message;
      }
      return t(fallback);
    },
    [t],
  );

  const [tab, setTab] = useState('new');

  // --- Naya batch form ---
  const [name, setName] = useState('');
  const [recipientsText, setRecipientsText] = useState('');
  const [templates, setTemplates] = useState<string[]>(['']);
  const [activeTemplate, setActiveTemplate] = useState(0);
  const [settings, setSettings] = useState<BatchSettings>({
    ...PRESETS.normal,
    check_numbers: true,
    dedupe: true,
    preset: 'normal',
    scheduled_at: '',
    quiet_hours: {
      enabled: false,
      start_hour: 22,
      end_hour: 8,
      timezone: browserTimezone(),
    },
    hourly_limit: 0,
    daily_limit: 0,
    instance_ids: [],
    media_urls: [],
    links: [],
    sequence: [],
    auto_delete_seconds: 0,
    retry_count: 0,
    retry_delay_seconds: 60,
    auto_stop_fail_percent: 0,
    auto_stop_min_sent: 20,
    ...defaultExtraBatchSettings(),
  });
  // Rotation ke liye chune gaye DOOSRE instance; ye instance
  // hamesha samooh me rehta hai (payload me sabse pehle).
  const [rotationIds, setRotationIds] = useState<string[]>([]);
  const [otherInstances, setOtherInstances] = useState<Instance[]>([]);
  const [othersLoading, setOthersLoading] = useState(false);
  const [othersError, setOthersError] = useState('');
  const [testPhone, setTestPhone] = useState('');
  const [testBusy, setTestBusy] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  // Galti sirf toast me gayab na ho — aakhri kadam me laal patti
  // bhi dikhti hai aur form usi jagah tak scroll ho jata hai.
  const [formProblem, setFormProblem] = useState<MessageKey | null>(null);
  const [openOptional, setOpenOptional] = useState<string[]>([]);
  const [presetRefreshKey, setPresetRefreshKey] = useState(0);
  const [starting, setStarting] = useState(false);
  const [estimateSeconds, setEstimateSeconds] = useState<number | null>(null);
  const [estimating, setEstimating] = useState(false);

  const parsed = useMemo(() => parseRecipients(recipientsText), [recipientsText]);
  const effectiveRecipients = useMemo(() => {
    if (!settings.dedupe) return parsed.recipients;
    const seen = new Set<string>();
    return parsed.recipients.filter((r) => {
      if (seen.has(r.phone)) return false;
      seen.add(r.phone);
      return true;
    });
  }, [parsed, settings.dedupe]);
  const cleanTemplates = useMemo(
    () => templates.map((tpl) => tpl.trim()).filter(Boolean),
    [templates],
  );
  const cleanMediaUrls = useMemo(
    () => settings.media_urls.map((url) => url.trim()).filter(Boolean),
    [settings.media_urls],
  );
  const cleanLinks = useMemo(
    () => settings.links.map((url) => url.trim()).filter(Boolean),
    [settings.links],
  );
  const cleanSequence = useMemo<BatchSequenceStep[]>(
    () =>
      settings.sequence.map((step) => ({
        type: step.type,
        text: step.text.trim(),
        media_url: step.media_url.trim(),
        gap_seconds: step.gap_seconds,
      })),
    [settings.sequence],
  );
  // Server ko jaane wala asal settings — khaali panktiyaan hati
  // hui, rotation samooh me ye instance sabse pehle.
  const payloadSettings = useMemo<BatchSettings>(
    () =>
      cleanExtraBatchSettings({
        ...settings,
        instance_ids: rotationIds.length > 0 ? [instance.id, ...rotationIds] : [],
        media_urls: cleanMediaUrls,
        links: cleanLinks,
        sequence: cleanSequence,
      }),
    [settings, rotationIds, instance.id, cleanMediaUrls, cleanLinks, cleanSequence],
  );

  // Samay ka andaza live — server se, na mile to sthaniya hisaab.
  const estimateSeq = useRef(0);
  useEffect(() => {
    const count = effectiveRecipients.length;
    if (count === 0) {
      setEstimateSeconds(null);
      setEstimating(false);
      return;
    }
    const seq = (estimateSeq.current += 1);
    setEstimating(true);
    const timer = window.setTimeout(() => {
      batchApi
        .estimate(apiKey, count, payloadSettings)
        .then((d) => {
          if (estimateSeq.current !== seq) return;
          setEstimateSeconds(
            Number.isFinite(d?.estimate_seconds)
              ? d.estimate_seconds
              : localEstimate(count, payloadSettings),
          );
        })
        .catch(() => {
          if (estimateSeq.current === seq) {
            setEstimateSeconds(localEstimate(count, payloadSettings));
          }
        })
        .finally(() => {
          if (estimateSeq.current === seq) setEstimating(false);
        });
    }, 450);
    return () => window.clearTimeout(timer);
  }, [apiKey, effectiveRecipients.length, payloadSettings]);

  const shownEstimate =
    estimateSeconds ?? localEstimate(effectiveRecipients.length, payloadSettings);

  const patchSettings = (patch: Partial<BatchSettings>) =>
    setSettings((prev) => ({ ...prev, ...patch }));

  // Gati wale maan haath se badle to preset custom ho jata hai.
  const patchPace = (patch: Partial<BatchSettings>) =>
    setSettings((prev) => ({ ...prev, ...patch, preset: '' }));

  const applyPreset = (preset: BatchPreset) => {
    if (!preset) {
      patchSettings({ preset: '' });
      return;
    }
    setSettings((prev) => ({ ...prev, ...PRESETS[preset], preset }));
  };

  // Rotation ke liye baaki instance — suchi na mile to bhi baaki
  // form chalta rahe, sirf ye hissa galti dikhata hai.
  const loadOtherInstances = useCallback(async () => {
    setOthersLoading(true);
    try {
      const all = await api.listInstances(apiKey);
      setOtherInstances(all.filter((inst) => inst.id !== instance.id));
      setOthersError('');
    } catch (e) {
      setOthersError(errText(e, 'sf.rotation.numbersFailed'));
    } finally {
      setOthersLoading(false);
    }
  }, [apiKey, instance.id, errText]);

  useEffect(() => {
    void loadOtherInstances();
  }, [loadOtherInstances]);

  const validateForm = (): MessageKey | null => {
    if (!name.trim()) return 'sf.need.name';
    if (effectiveRecipients.length === 0) return 'sf.need.recipients';
    // Kram ho to template zaroori nahi — kadam hi sandesh hain.
    // Poll/voice/location jaise prakar me bhi template vaikalpik
    // hai (caption/saath ka sandesh); bhasha-sandesh bhara ho to
    // text prakar me bhi template ke bina chalega.
    const hasLanguageMessage = Object.values(settings.language_messages).some((v) =>
      v.trim(),
    );
    if (
      settings.kind === 'text' &&
      cleanTemplates.length === 0 &&
      cleanSequence.length === 0 &&
      !hasLanguageMessage
    ) {
      return 'sf.need.template';
    }
    if (settings.delay_max_seconds < settings.delay_min_seconds) return 'sf.need.delay';
    if (
      settings.scheduled_at &&
      new Date(settings.scheduled_at).getTime() <= Date.now()
    ) {
      return 'sf.need.schedulePast';
    }
    if (
      settings.quiet_hours.enabled &&
      settings.quiet_hours.start_hour === settings.quiet_hours.end_hour
    ) {
      return 'sf.need.quietHours';
    }
    if (
      settings.hourly_limit > 0 &&
      settings.daily_limit > 0 &&
      settings.daily_limit < settings.hourly_limit
    ) {
      return 'sf.need.limits';
    }
    if (cleanMediaUrls.some((url) => !isHttpUrl(url))) return 'sf.need.mediaUrl';
    if (cleanLinks.some((url) => !isHttpUrl(url))) return 'sf.need.linkUrl';
    if (
      cleanSequence.some((step) =>
        step.type === 'media' ? !isHttpUrl(step.media_url) : !step.text,
      )
    ) {
      return 'sf.need.sequenceStep';
    }
    // Extra settings ki jaanch — prakar ke hisse, A/B, repeat, follow-up.
    return validateExtraBatchSettings(settings, cleanTemplates);
  };

  // Har galti ki jagah — band vaikalpik hissa khulta hai aur
  // form wahi tak jaakar us khane par dhyaan deta hai.
  const PROBLEM_TARGET: Partial<Record<MessageKey, { id: string; open?: string }>> = {
    'sf.need.name': { id: 'sf-name' },
    'sf.need.recipients': { id: 'sf-recipients' },
    'sf.need.template': { id: 'sf-template-0' },
    'sf.need.delay': { id: 'sf-delay-min' },
    'sf.need.schedulePast': { id: 'sf-scheduled-at', open: 'schedule' },
    'sf.need.quietHours': { id: 'sf-quiet-start', open: 'schedule' },
    'sf.need.limits': { id: 'sf-hourly-limit', open: 'schedule' },
    'sf.need.mediaUrl': { id: 'sf-media-url-0', open: 'rotation' },
    'sf.need.linkUrl': { id: 'sf-link-0', open: 'rotation' },
    'sf.need.sequenceStep': { id: 'sf-sequence-add', open: 'sequence' },
    'sf.need.pollQuestion': { id: 'sf-poll-question' },
    'sf.need.pollOptions': { id: 'sf-poll-option-0' },
    'sf.need.voiceUrl': { id: 'sf-voice-url' },
    'sf.need.location': { id: 'sf-location-lat' },
    'sf.need.contactName': { id: 'sf-contact-name' },
    'sf.need.contactPhone': { id: 'sf-contact-phone' },
    'sf.need.stickerUrl': { id: 'sf-sticker-url' },
    'sf.need.statusText': { id: 'sf-status-text' },
    'sf.need.statusMedia': { id: 'sf-status-media' },
    'sf.need.abTemplates': { id: 'sf-template-0' },
    'sf.need.repeatTime': { id: 'sf-repeat-time', open: 'advanced' },
    'sf.need.followup': { id: 'sf-followup-message-0', open: 'advanced' },
  };

  const jumpToProblem = (problem: MessageKey) => {
    const target = PROBLEM_TARGET[problem];
    if (!target) return;
    if (target.open) {
      setOpenOptional((prev) =>
        prev.includes(target.open!) ? prev : [...prev, target.open!],
      );
    }
    window.setTimeout(() => {
      const el = document.getElementById(target.id);
      el?.scrollIntoView({ behavior: 'smooth', block: 'center' });
      if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) {
        el.focus({ preventScroll: true });
      }
    }, 120);
  };

  const tryStart = () => {
    const problem = validateForm();
    if (problem) {
      setFormProblem(problem);
      message.warning(t(problem));
      jumpToProblem(problem);
      return;
    }
    setFormProblem(null);
    setConfirmOpen(true);
  };

  // Form badle to purani galti-patti hatao.
  useEffect(() => {
    setFormProblem(null);
  }, [name, recipientsText, templates, settings]);

  // Aakhri kadam ki jaanch suchi — kya tayyar hai, kya baaki.
  const messageReady =
    settings.kind !== 'text' ||
    cleanTemplates.length > 0 ||
    cleanSequence.length > 0 ||
    Object.values(settings.language_messages).some((v) => v.trim());
  const checklist: { ok: boolean; text: string; problem?: MessageKey }[] = [
    { ok: !!name.trim(), text: t('sf.check.name'), problem: 'sf.need.name' },
    {
      ok: effectiveRecipients.length > 0,
      text: t('sf.check.recipients', { count: effectiveRecipients.length }),
      problem: 'sf.need.recipients',
    },
    { ok: messageReady, text: t('sf.check.message'), problem: 'sf.need.template' },
    {
      ok: true,
      text: t('sf.check.pace', {
        preset: settings.preset ? t(`sf.preset.${settings.preset}` as MessageKey) : t('sf.preset.custom'),
      }),
    },
    ...(effectiveRecipients.length > 0
      ? [
          {
            ok: true,
            text: t('sf.check.estimate', { time: formatDuration(t, shownEstimate) }),
          },
        ]
      : []),
  ];
  const checklistReady = checklist.every((item) => item.ok);

  // Vaikalpik hisso ke shirshak me chalu haalat ka saar.
  const optionalLabel = (title: string, summaries: string[]) => (
    <span className="sf-collapse-label">
      {title}
      {summaries.length > 0 && (
        <Typography.Text type="secondary" style={{ fontSize: 13, fontWeight: 400 }}>
          {summaries.join(' · ')}
        </Typography.Text>
      )}
    </span>
  );
  const advancedOnCount = [
    settings.group_mentions,
    settings.name_image,
    settings.ab_test,
    settings.require_approval,
    !!settings.segment_label.trim(),
    Object.values(settings.language_messages).some((v) => v.trim()),
    !!settings.repeat.every,
    settings.followup.after_days > 0,
    settings.recipient_limit_days > 0 && settings.recipient_limit_count > 0,
  ].filter(Boolean).length;

  // --- Batch suchi + report ---
  const [batches, setBatches] = useState<Batch[]>([]);
  const [batchesLoading, setBatchesLoading] = useState(false);
  const [batchesError, setBatchesError] = useState('');
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [detail, setDetail] = useState<Batch | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');
  const [reportSearch, setReportSearch] = useState('');
  const [actionBusy, setActionBusy] = useState('');
  // Report hisse — click suchi, audit suchi, edit modal.
  const [clicks, setClicks] = useState<BatchClick[] | null>(null);
  const [clicksTotal, setClicksTotal] = useState(0);
  const [clicksLoading, setClicksLoading] = useState(false);
  const [clicksError, setClicksError] = useState('');
  const [auditEntries, setAuditEntries] = useState<BatchAuditEntry[] | null>(null);
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditError, setAuditError] = useState('');
  const [editBatch, setEditBatch] = useState<Batch | null>(null);

  const refreshBatches = useCallback(
    async (silent = false) => {
      if (!silent) setBatchesLoading(true);
      try {
        const all = await batchApi.list(apiKey);
        // Suchi me instance_id aata ho to sirf is instance ke
        // batch dikhao; na aata ho to jo aaya wahi is page ka hai.
        const mine = all.some((b) => b.instance_id)
          ? all.filter((b) => b.instance_id === instance.id)
          : all;
        mine.sort((a, b) =>
          String(b.created_at ?? '').localeCompare(String(a.created_at ?? '')),
        );
        setBatches(mine);
        setBatchesError('');
      } catch (e) {
        if (!silent) setBatchesError(errText(e, 'sf.batches.loadFailed'));
      } finally {
        if (!silent) setBatchesLoading(false);
      }
    },
    [apiKey, instance.id, errText],
  );

  const loadDetail = useCallback(
    async (id: string, silent = false) => {
      if (!silent) setDetailLoading(true);
      try {
        const data = await batchApi.get(apiKey, id);
        setDetail(data);
        setDetailError('');
        setBatches((prev) =>
          prev.map((b) => (b.id === data.id ? { ...b, ...data, recipients: b.recipients } : b)),
        );
      } catch (e) {
        if (!silent) setDetailError(errText(e, 'sf.report.loadFailed'));
      } finally {
        if (!silent) setDetailLoading(false);
      }
    },
    [apiKey, errText],
  );

  useEffect(() => {
    void refreshBatches();
  }, [refreshBatches]);

  // Live report — chalta batch ho tabhi har 5 second me taaza karo.
  const anyActive = batches.some((b) => ACTIVE_STATUSES.has(normalizeStatus(b.status)));
  const detailActive =
    !!detail && ACTIVE_STATUSES.has(normalizeStatus(detail.status)) && detail.id === selectedId;
  useEffect(() => {
    if (!anyActive && !detailActive) return;
    const id = window.setInterval(() => {
      void refreshBatches(true);
      if (selectedId && detailActive) void loadDetail(selectedId, true);
    }, 5000);
    return () => window.clearInterval(id);
  }, [anyActive, detailActive, selectedId, refreshBatches, loadDetail]);

  const openReport = (batch: Batch) => {
    if (batch.id !== selectedId) {
      setClicks(null);
      setClicksError('');
      setAuditEntries(null);
      setAuditError('');
    }
    setSelectedId(batch.id);
    setDetail(batch.recipients ? batch : null);
    setDetailError('');
    void loadDetail(batch.id);
  };

  // Manzoori chahiye? Sthiti waisi ho, ya require_approval laga
  // ho aur batch abhi shuru na hua ho aur manzoori mili na ho.
  const needsApproval = (batch: Batch): boolean => {
    const status = normalizeStatus(batch.status);
    if (APPROVAL_STATUSES.has(status)) return true;
    if (
      batch.approval_status &&
      APPROVAL_STATUSES.has(normalizeStatus(batch.approval_status))
    ) {
      return true;
    }
    return (
      batch.settings?.require_approval === true &&
      !batch.approved_at &&
      ['pending', 'queued', 'scheduled'].includes(status)
    );
  };

  const copyBatch = async (batch: Batch) => {
    setActionBusy(`copy:${batch.id}`);
    try {
      const copied = await batchApi.copy(apiKey, batch.id);
      message.success(t('sf.batches.copied'));
      await refreshBatches(true);
      if (copied?.id) {
        setSelectedId(copied.id);
        setDetail(copied);
        setClicks(null);
        setAuditEntries(null);
        void loadDetail(copied.id, true);
      }
    } catch (e) {
      message.error(errText(e, 'sf.batches.copyFailed'));
    } finally {
      setActionBusy('');
    }
  };

  const approveBatch = async (batch: Batch) => {
    setActionBusy(`approve:${batch.id}`);
    try {
      const updated = await batchApi.approve(apiKey, batch.id);
      if (updated && updated.id) {
        setBatches((prev) => prev.map((b) => (b.id === updated.id ? { ...b, ...updated } : b)));
        setDetail((prev) =>
          prev && prev.id === updated.id ? { ...prev, ...updated } : prev,
        );
      }
      message.success(t('sf.batches.approved'));
      void refreshBatches(true);
      if (selectedId === batch.id) void loadDetail(batch.id, true);
    } catch (e) {
      message.error(errText(e, 'sf.batches.approveFailed'));
    } finally {
      setActionBusy('');
    }
  };

  const downloadCsv = async (batch: Batch) => {
    setActionBusy(`csv:${batch.id}`);
    try {
      const { blob, filename } = await batchApi.downloadReportCsv(apiKey, batch.id);
      const url = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = url;
      link.download = filename;
      document.body.appendChild(link);
      link.click();
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      message.success(t('sf.batches.csvDone'));
    } catch (e) {
      message.error(errText(e, 'sf.batches.csvFailed'));
    } finally {
      setActionBusy('');
    }
  };

  const loadClicks = useCallback(
    async (id: string) => {
      setClicksLoading(true);
      try {
        const data = await batchApi.clicks(apiKey, id);
        setClicks(data.clicks);
        setClicksTotal(data.total);
        setClicksError('');
      } catch (e) {
        setClicksError(errText(e, 'sf.clicks.loadFailed'));
      } finally {
        setClicksLoading(false);
      }
    },
    [apiKey, errText],
  );

  const loadAudit = useCallback(
    async (id: string) => {
      setAuditLoading(true);
      try {
        setAuditEntries(await batchApi.audit(apiKey, id));
        setAuditError('');
      } catch (e) {
        setAuditError(errText(e, 'sf.audit.loadFailed'));
      } finally {
        setAuditLoading(false);
      }
    },
    [apiKey, errText],
  );

  // Click/audit button report kholkar wahi hissa bhar deta hai.
  const openClicks = (batch: Batch) => {
    openReport(batch);
    void loadClicks(batch.id);
  };

  const openAudit = (batch: Batch) => {
    openReport(batch);
    void loadAudit(batch.id);
  };

  // Save kiya preset form par lagao — sandesh, settings aur
  // rotation samooh teeno preset se aate hain.
  const applySavedPreset = (preset: SavedBatchPreset) => {
    setSettings((prev) => ({
      ...mergeBatchSettings(preset.settings, prev),
      preset_name: preset.name,
    }));
    setTemplates(preset.messages.length > 0 ? preset.messages : ['']);
    setActiveTemplate(0);
    const ids = (preset.settings.instance_ids ?? []).filter(
      (id) => id !== instance.id,
    );
    setRotationIds(ids);
  };

  const batchAction = async (batch: Batch, action: 'pause' | 'resume' | 'cancel') => {
    setActionBusy(`${action}:${batch.id}`);
    try {
      const updated = await batchApi[action](apiKey, batch.id);
      if (updated && updated.id) {
        setBatches((prev) => prev.map((b) => (b.id === updated.id ? { ...b, ...updated } : b)));
        setDetail((prev) =>
          prev && prev.id === updated.id ? { ...prev, ...updated } : prev,
        );
      }
      message.success(
        t(
          action === 'pause'
            ? 'sf.batches.paused'
            : action === 'resume'
              ? 'sf.batches.resumed'
              : 'sf.batches.cancelled',
        ),
      );
      void refreshBatches(true);
      if (selectedId === batch.id) void loadDetail(batch.id, true);
    } catch (e) {
      message.error(errText(e, 'sf.batches.actionFailed'));
    } finally {
      setActionBusy('');
    }
  };

  const startBatch = async () => {
    const problem = validateForm();
    if (problem) {
      message.warning(t(problem));
      setConfirmOpen(false);
      return;
    }
    setStarting(true);
    try {
      const created = await batchApi.create(apiKey, {
        instance_id: instance.id,
        name: name.trim(),
        recipients: effectiveRecipients,
        messages: cleanTemplates,
        settings: payloadSettings,
      });
      message.success(
        t(settings.scheduled_at ? 'sf.start.scheduled' : 'sf.start.started'),
      );
      setConfirmOpen(false);
      setName('');
      setTab('batches');
      await refreshBatches(true);
      if (created?.id) {
        setSelectedId(created.id);
        setDetail(created);
        void loadDetail(created.id, true);
      }
    } catch (e) {
      message.error(errText(e, 'sf.start.failed'));
    } finally {
      setStarting(false);
    }
  };

  const sendTest = async () => {
    const phone = normalizePhone(testPhone);
    if (!isValidPhone(phone)) {
      message.warning(t('sf.need.phone'));
      return;
    }
    const testText =
      cleanTemplates[0] ||
      cleanSequence.find((step) => step.text)?.text ||
      settings.language_messages.en.trim() ||
      (settings.kind === 'poll'
        ? settings.poll.question.trim()
        : settings.kind === 'status'
          ? settings.status.text.trim()
          : '');
    if (!testText) {
      message.warning(t('sf.need.template'));
      return;
    }
    setTestBusy(true);
    try {
      await batchApi.test(
        apiKey,
        instance.id,
        phone,
        renderTemplate(testText, effectiveRecipients[0] ?? null, true, cleanLinks[0]),
      );
      message.success(t('sf.test.sent'));
    } catch (e) {
      message.error(errText(e, 'sf.test.failed'));
    } finally {
      setTestBusy(false);
    }
  };

  // --- Opt-out suchi ---
  const [optouts, setOptouts] = useState<Optout[]>([]);
  const [optoutsLoading, setOptoutsLoading] = useState(false);
  const [optoutsError, setOptoutsError] = useState('');
  const [optoutPhone, setOptoutPhone] = useState('');
  const [optoutBusy, setOptoutBusy] = useState(false);
  const [optoutSearch, setOptoutSearch] = useState('');

  const refreshOptouts = useCallback(
    async (silent = false) => {
      if (!silent) setOptoutsLoading(true);
      try {
        const list = await optoutApi.list(apiKey);
        setOptouts(list.filter((o) => o && o.phone));
        setOptoutsError('');
      } catch (e) {
        if (!silent) setOptoutsError(errText(e, 'sf.optouts.loadFailed'));
      } finally {
        if (!silent) setOptoutsLoading(false);
      }
    },
    [apiKey, errText],
  );

  useEffect(() => {
    void refreshOptouts();
  }, [refreshOptouts]);

  const addOptout = async () => {
    const phone = normalizePhone(optoutPhone);
    if (!isValidPhone(phone)) {
      message.warning(t('sf.need.phone'));
      return;
    }
    setOptoutBusy(true);
    try {
      await optoutApi.add(apiKey, phone);
      message.success(t('sf.optouts.added'));
      setOptoutPhone('');
      void refreshOptouts(true);
    } catch (e) {
      message.error(errText(e, 'sf.optouts.addFailed'));
    } finally {
      setOptoutBusy(false);
    }
  };

  const removeOptout = async (optout: Optout) => {
    setOptoutBusy(true);
    try {
      await optoutApi.remove(apiKey, optout.phone);
      message.success(t('sf.optouts.removed'));
      setOptouts((prev) => prev.filter((o) => o.phone !== optout.phone));
      void refreshOptouts(true);
    } catch (e) {
      message.error(errText(e, 'sf.optouts.removeFailed'));
    } finally {
      setOptoutBusy(false);
    }
  };

  const batchStatusTag = (status: string) => {
    const known = BATCH_STATUS[normalizeStatus(status)];
    return <StatusTag color={known?.color}>{known ? t(known.label) : status || '—'}</StatusTag>;
  };

  const recipientStatusTag = (status: string) => {
    const known = RECIPIENT_STATUS[normalizeStatus(status)];
    return <StatusTag color={known?.color}>{known ? t(known.label) : status || '—'}</StatusTag>;
  };

  const countBoxes = (batch: Batch) => (
    <Space wrap size={[14, 4]}>
      {(
        [
          ['sf.count.total', batch.total],
          ['sf.count.sent', batch.sent],
          ['sf.count.failed', batch.failed],
          ['sf.count.skipped', batch.skipped],
          ['sf.count.pending', batch.pending],
        ] as [MessageKey, number][]
      ).map(([label, value]) => (
        <span key={label} style={{ fontSize: 13 }}>
          <Typography.Text type="secondary">{t(label)}: </Typography.Text>
          <strong>{value ?? 0}</strong>
        </span>
      ))}
    </Space>
  );

  // Nirdharit batch ka shuru-samay aur ruke batch ka karan —
  // suchi aur report dono me yahi panktiyaan dikhti hain.
  const batchMetaLines = (batch: Batch) => {
    const status = normalizeStatus(batch.status);
    const showReason =
      !!batch.stop_reason &&
      ['stopped', 'auto_stopped', 'failed', 'cancelled'].includes(status);
    const bs = batch.settings;
    const notes: string[] = [];
    if (bs?.kind && bs.kind !== 'text') notes.push(t(KIND_LABEL[bs.kind]));
    if (bs?.segment_label) notes.push(bs.segment_label);
    if (bs?.preset_name) notes.push(bs.preset_name);
    if (bs?.ab_test) notes.push(t('sf.abTest'));
    if (bs?.repeat?.every) {
      notes.push(
        `${t(
          bs.repeat.every === 'daily'
            ? 'sf.repeat.daily'
            : bs.repeat.every === 'weekly'
              ? 'sf.repeat.weekly'
              : 'sf.repeat.monthly',
        )}${bs.repeat.time ? ` · ${bs.repeat.time}` : ''}`,
      );
    }
    if (needsApproval(batch)) notes.push(t('sf.status.awaitingApproval'));
    if (!batch.scheduled_at && !showReason && notes.length === 0) return null;
    return (
      <Space direction="vertical" size={4} style={{ width: '100%' }}>
        {notes.length > 0 && (
          <Typography.Text type="secondary" style={{ fontSize: 12.5 }}>
            {notes.join(' · ')}
          </Typography.Text>
        )}
        {batch.scheduled_at && (
          <Typography.Text type="secondary" style={{ fontSize: 12.5 }}>
            {t('sf.batches.scheduledFor', { time: formatDateTime(batch.scheduled_at) })}
          </Typography.Text>
        )}
        {showReason && (
          <Typography.Text type="danger" style={{ fontSize: 12.5 }}>
            {t('sf.batches.reason', { reason: batch.stop_reason ?? '' })}
          </Typography.Text>
        )}
      </Space>
    );
  };

  // Mukhya kaam saamne, baaki ⋮ me — aath button ki deewaar
  // phone par toot-ti thi aur asal kaam (report/manzoori) dabta tha.
  const batchButtons = (batch: Batch) => {
    const status = normalizeStatus(batch.status);
    const busy = actionBusy.endsWith(`:${batch.id}`);
    const canEdit =
      !readOnly &&
      [
        'scheduled',
        'queued',
        'pending',
        'running',
        'sending',
        'paused',
        ...APPROVAL_STATUSES,
      ].includes(status);
    return (
      <Space wrap size={6}>
        <Button size="small" icon={<EyeOutlined />} onClick={() => openReport(batch)}>
          {t('sf.batches.view')}
        </Button>
        {!readOnly && needsApproval(batch) && (
          <Popconfirm
            title={t('sf.batches.approveConfirmTitle')}
            description={t('sf.batches.approveConfirmText', {
              name: batch.name || batch.id,
            })}
            okText={t('sf.batches.approve')}
            cancelText={t('common.cancel')}
            onConfirm={() => void approveBatch(batch)}
          >
            <Button
              size="small"
              type="primary"
              icon={<CheckCircleOutlined />}
              loading={actionBusy === `approve:${batch.id}`}
              disabled={busy}
            >
              {t('sf.batches.approve')}
            </Button>
          </Popconfirm>
        )}
        {!readOnly && ['queued', 'pending', 'running', 'sending'].includes(status) && (
          <Button
            size="small"
            icon={<PauseCircleOutlined />}
            loading={actionBusy === `pause:${batch.id}`}
            disabled={busy}
            onClick={() => void batchAction(batch, 'pause')}
          >
            {t('sf.batches.pause')}
          </Button>
        )}
        {!readOnly && status === 'paused' && (
          <Button
            size="small"
            icon={<PlayCircleOutlined />}
            loading={actionBusy === `resume:${batch.id}`}
            disabled={busy}
            onClick={() => void batchAction(batch, 'resume')}
          >
            {t('sf.batches.resume')}
          </Button>
        )}
        <Dropdown
          trigger={['click']}
          menu={{
            items: [
              ...(canEdit
                ? [
                    {
                      key: 'edit',
                      icon: <EditOutlined />,
                      label: t('sf.batches.edit'),
                      disabled: busy,
                      onClick: () => setEditBatch(batch),
                    },
                  ]
                : []),
              ...(!readOnly
                ? [
                    {
                      key: 'copy',
                      icon: <CopyOutlined />,
                      label: t('sf.batches.copy'),
                      disabled: busy,
                      onClick: () => void copyBatch(batch),
                    },
                  ]
                : []),
              {
                key: 'csv',
                icon: <DownloadOutlined />,
                label: t('sf.batches.csv'),
                disabled: busy,
                onClick: () => void downloadCsv(batch),
              },
              {
                key: 'clicks',
                icon: <LinkOutlined />,
                label: t('sf.batches.clicks'),
                onClick: () => openClicks(batch),
              },
              {
                key: 'audit',
                icon: <HistoryOutlined />,
                label: t('sf.batches.audit'),
                onClick: () => openAudit(batch),
              },
              ...(!readOnly && !TERMINAL_STATUSES.has(status)
                ? [
                    { type: 'divider' as const },
                    {
                      key: 'cancel',
                      danger: true,
                      icon: <StopOutlined />,
                      label: t('sf.batches.cancel'),
                      disabled: busy,
                      onClick: () =>
                        modal.confirm({
                          title: t('sf.batches.cancelConfirmTitle'),
                          content: t('sf.batches.cancelConfirmText'),
                          okText: t('sf.batches.cancelOk'),
                          okButtonProps: { danger: true },
                          cancelText: t('common.cancel'),
                          onOk: () => void batchAction(batch, 'cancel'),
                        }),
                    },
                  ]
                : []),
            ],
          }}
        >
          <Button
            size="small"
            icon={<EllipsisOutlined />}
            aria-label={t('common.moreActions')}
            loading={busy}
          />
        </Dropdown>
      </Space>
    );
  };

  const reportRecipients = useMemo(() => {
    const list = detail?.recipients ?? [];
    const q = reportSearch.trim().toLowerCase();
    if (!q) return list;
    return list.filter(
      (r) =>
        (r.phone || '').includes(q) || (r.name || '').toLowerCase().includes(q),
    );
  }, [detail, reportSearch]);

  const visibleOptouts = useMemo(() => {
    const q = optoutSearch.trim();
    return q ? optouts.filter((o) => o.phone.includes(q)) : optouts;
  }, [optouts, optoutSearch]);

  const numberField = (
    id: string,
    label: MessageKey,
    value: number,
    onChange: (value: number) => void,
    min: number,
    max: number,
    help?: MessageKey,
  ) => (
    <Field id={id} label={t(label)}>
      <InputNumber
        id={id}
        value={value}
        min={min}
        max={max}
        disabled={readOnly}
        onChange={(v) => onChange(typeof v === 'number' && Number.isFinite(v) ? v : min)}
        style={{ width: '100%' }}
      />
      {help && (
        <div style={{ fontSize: 12, color: '#5c6f76', marginTop: 4 }}>{t(help)}</div>
      )}
    </Field>
  );

  // Media/link rotation ki suchi — har pankti ek URL, khaali
  // panktiyaan bhejte samay hat jati hain.
  const urlListField = (
    id: string,
    label: MessageKey,
    help: MessageKey,
    placeholder: MessageKey,
    addLabel: MessageKey,
    removeLabel: MessageKey,
    values: string[],
    onChange: (values: string[]) => void,
  ) => {
    const shown = values.length > 0 ? values : [''];
    return (
      <Field id={`${id}-0`} label={t(label)}>
        <Space direction="vertical" size={8} style={{ width: '100%' }}>
          {shown.map((value, idx) => (
            <Space.Compact key={idx} style={{ width: '100%' }}>
              <Input
                id={`${id}-${idx}`}
                aria-label={t(label)}
                placeholder={t(placeholder)}
                value={value}
                disabled={readOnly}
                inputMode="url"
                autoComplete="off"
                onChange={(e) =>
                  onChange(shown.map((v, i) => (i === idx ? e.target.value : v)))
                }
              />
              {shown.length > 1 && (
                <Button
                  icon={<DeleteOutlined />}
                  aria-label={t(removeLabel)}
                  disabled={readOnly}
                  onClick={() => onChange(shown.filter((_, i) => i !== idx))}
                />
              )}
            </Space.Compact>
          ))}
          <div>
            <Button
              size="small"
              icon={<PlusOutlined />}
              disabled={readOnly}
              onClick={() => onChange([...shown, ''])}
            >
              {t(addLabel)}
            </Button>
          </div>
          <div style={{ fontSize: 12, color: '#5c6f76' }}>{t(help)}</div>
        </Space>
      </Field>
    );
  };

  const hourOptions = Array.from({ length: 24 }, (_, hour) => ({
    value: hour,
    label: `${String(hour).padStart(2, '0')}:00`,
  }));
  const timezoneOptions = Array.from(
    new Set([settings.quiet_hours.timezone, browserTimezone(), ...TIMEZONES]),
  ).map((tz) => ({ value: tz, label: tz }));

  const gridStyle = {
    display: 'grid',
    gridTemplateColumns: `repeat(auto-fit, minmax(${isPhone ? 140 : 180}px, 1fr))`,
    gap: 14,
  } as const;

  // Naya batch — kadam-dar-kadam: pehle zaroori cheezein
  // (kise, kya, kitni gati, jaanch), vaikalpik hisse band
  // dabbo me beech me, taaki pehli baar wala bina sikhaye
  // batch bana sake aur shuru button kabhi na khoye.
  const newBatchTab = (
    <>
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {/* Koi intro/3-kadam saacha nahi — form hi shuruaat hai.
          Zaroori chetaavni (opt-in, opt-out chhoot) chipki patti
          aur pushti me pehle se hai, yahan dohraai nahi. */}
      <SavedPresetsCard
        apiKey={apiKey}
        readOnly={readOnly}
        presetName={settings.preset_name}
        refreshKey={presetRefreshKey}
        onApply={applySavedPreset}
      />

      <section style={{ width: '100%' }}>
        <h3 style={{ margin: '0 0 4px', fontSize: 16 }}>{t('sf.step1.title')}</h3>
        <p style={{ margin: '0 0 16px', fontSize: 13, color: '#5c6f76', lineHeight: 1.55 }}>{t('sf.step1.sub')}</p>
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          <Field id="sf-name" label={t('sf.name.label')}>
            <Input
              id="sf-name"
              placeholder={t('sf.name.placeholder')}
              value={name}
              disabled={readOnly}
              maxLength={120}
              onChange={(e) => setName(e.target.value)}
            />
            <div style={{ fontSize: 12, color: '#5c6f76', marginTop: 6 }}>
              {t('sf.name.help')}
            </div>
          </Field>

          <Field id="sf-recipients" label={t('sf.recipients.label')}>
            <Input.TextArea
              id="sf-recipients"
              placeholder={t('sf.recipients.placeholder')}
              value={recipientsText}
              disabled={readOnly}
              autoSize={{ minRows: 5, maxRows: 12 }}
              onChange={(e) => setRecipientsText(e.target.value)}
              style={{ fontFamily: 'ui-monospace, Menlo, Consolas, monospace', fontSize: 13 }}
            />
            <div style={{ fontSize: 12, color: '#5c6f76', marginTop: 6 }}>
              {t('sf.recipients.help')}
            </div>
            <Space wrap size={8} style={{ marginTop: 10 }}>
              <Upload
                accept=".csv,.txt,text/csv,text/plain"
                showUploadList={false}
                disabled={readOnly}
                beforeUpload={(file) => {
                  file
                    .text()
                    .then((text) =>
                      setRecipientsText((prev) =>
                        prev.trim() ? `${prev.trim()}\n${text.trim()}` : text.trim(),
                      ),
                    )
                    .catch(() => message.error(t('sf.recipients.fileFailed')));
                  return Upload.LIST_IGNORE;
                }}
              >
                <Button icon={<UploadOutlined />} disabled={readOnly}>
                  {t('sf.recipients.upload')}
                </Button>
              </Upload>
              {recipientsText.trim() && (
                <Button
                  icon={<DeleteOutlined />}
                  disabled={readOnly}
                  onClick={() => setRecipientsText('')}
                >
                  {t('sf.recipients.clear')}
                </Button>
              )}
              {effectiveRecipients.length > 0 ? (
                <span style={{ color: '#1c7c4d', fontWeight: 600, fontSize: 13 }}>
                  {t('sf.recipients.count', { count: effectiveRecipients.length })}
                </span>
              ) : (
                <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                  {t('sf.recipients.empty')}
                </Typography.Text>
              )}
              {parsed.invalid > 0 && (
                <span style={{ color: '#b7791f', fontWeight: 600, fontSize: 13 }}>
                  {t('sf.recipients.invalid', { count: parsed.invalid })}
                </span>
              )}
              {settings.dedupe && parsed.duplicates > 0 && (
                <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                  {t('sf.recipients.duplicates', { count: parsed.duplicates })}
                </Typography.Text>
              )}
            </Space>
          </Field>

        </Space>
      </section>

      <section style={{ borderTop: '1px solid #e3ebed', paddingTop: 18, width: '100%' }}>
        <h3 style={{ margin: '0 0 4px', fontSize: 16 }}>{t('sf.step2.title')}</h3>
        <p style={{ margin: '0 0 16px', fontSize: 13, color: '#5c6f76', lineHeight: 1.55 }}>{t('sf.step2.sub')}</p>
        <Space direction="vertical" size={20} style={{ width: '100%' }}>
      <MessageKindCard
        settings={settings}
        patch={patchSettings}
        readOnly={readOnly}
        isPhone={isPhone}
      />

          <Field
            id="sf-template-0"
            label={t(
              settings.kind === 'text'
                ? 'sf.templates.label'
                : 'sf.templates.captionLabel',
            )}
          >
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {templates.map((template, idx) => (
                <Space.Compact key={idx} style={{ width: '100%', alignItems: 'stretch' }}>
                  <Input.TextArea
                    id={`sf-template-${idx}`}
                    aria-label={t('sf.templates.placeholder', { n: idx + 1 })}
                    placeholder={t('sf.templates.placeholder', { n: idx + 1 })}
                    value={template}
                    disabled={readOnly}
                    autoSize={{ minRows: 2, maxRows: 6 }}
                    onFocus={() => setActiveTemplate(idx)}
                    onChange={(e) =>
                      setTemplates((prev) =>
                        prev.map((tpl, i) => (i === idx ? e.target.value : tpl)),
                      )
                    }
                  />
                  {templates.length > 1 && (
                    <Button
                      icon={<DeleteOutlined />}
                      aria-label={t('sf.templates.remove')}
                      disabled={readOnly}
                      onClick={() =>
                        setTemplates((prev) => prev.filter((_, i) => i !== idx))
                      }
                    />
                  )}
                </Space.Compact>
              ))}
              <Space wrap size={6}>
                <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                  {t('sf.templates.vars')}
                </Typography.Text>
                {['{{name}}', '{{city}}', '{{phone}}', '{{link}}'].map((variable) => (
                  <Button
                    key={variable}
                    size="small"
                    disabled={readOnly}
                    onClick={() =>
                      setTemplates((prev) =>
                        prev.map((tpl, i) =>
                          i === Math.min(activeTemplate, prev.length - 1)
                            ? `${tpl}${tpl && !tpl.endsWith(' ') ? ' ' : ''}${variable}`
                            : tpl,
                        ),
                      )
                    }
                  >
                    {variable}
                  </Button>
                ))}
                <Button
                  size="small"
                  icon={<PlusOutlined />}
                  disabled={readOnly}
                  onClick={() => {
                    setTemplates((prev) => [...prev, '']);
                    setActiveTemplate(templates.length);
                  }}
                >
                  {t('sf.templates.add')}
                </Button>
              </Space>
              <div style={{ fontSize: 12, color: '#5c6f76' }}>{t('sf.templates.help')}</div>
            </Space>
          </Field>
        </Space>
      </section>

      <section style={{ borderTop: '1px solid #e3ebed', paddingTop: 18, width: '100%' }}>
        <h3 style={{ margin: '0 0 4px', fontSize: 16 }}>{t('sf.step3.title')}</h3>
        <p style={{ margin: '0 0 16px', fontSize: 13, color: '#5c6f76', lineHeight: 1.55 }}>{t('sf.step3.sub')}</p>
        <Field id="sf-preset" label={t('sf.preset.label')}>
          {/* Saada radio suchi — tile, icon, hara tick-gola aur
              Recommended badge nahi; sifarish naam ke saath saada
              shabd me, gati ke asal ankde usi pankti me. */}
          <div role="radiogroup" aria-label={t('sf.preset.label')}>
            {(['safe', 'normal', 'fast'] as Exclude<BatchPreset, ''>[]).map((preset) => {
              const active = settings.preset === preset;
              const values = PRESETS[preset];
              return (
                <label
                  key={preset}
                  style={{
                    display: 'flex',
                    gap: 10,
                    alignItems: 'flex-start',
                    padding: '8px 0',
                    borderTop: '1px solid #e7edef',
                    cursor: readOnly ? 'not-allowed' : 'pointer',
                  }}
                >
                  <input
                    type="radio"
                    name="sf-preset"
                    checked={active}
                    disabled={readOnly}
                    onChange={() => applyPreset(preset)}
                    style={{ marginTop: 4, accentColor: '#0e7c86' }}
                  />
                  <span>
                    <strong style={active ? { color: '#0a6670' } : undefined}>
                      {t(`sf.preset.${preset}` as MessageKey)}
                    </strong>
                    {preset === 'normal' && (
                      <span style={{ color: '#5c6f76', fontSize: 12.5 }}>
                        {' '}
                        ({t('sf.preset.recommended')})
                      </span>
                    )}
                    <span style={{ display: 'block', fontSize: 12.5, color: '#5c6f76', lineHeight: 1.5 }}>
                      {t(`sf.preset.${preset}Help` as MessageKey)}{' '}
                      {t('sf.preset.summary', {
                        min: values.delay_min_seconds,
                        max: values.delay_max_seconds,
                        size: values.batch_size,
                        rest: formatDuration(t, values.rest_seconds),
                      })}
                    </span>
                  </span>
                </label>
              );
            })}
          </div>
          <div style={{ fontSize: 12, color: '#5c6f76', marginTop: 6 }}>
            {!settings.preset && (
              <strong style={{ color: '#7a4d08', marginInlineEnd: 8 }}>
                {t('sf.preset.custom')}
              </strong>
            )}
            {t('sf.preset.help')}
          </div>
        </Field>
        <div style={{ ...gridStyle, marginTop: 16 }}>
          {numberField(
            'sf-typing',
            'sf.settings.typing',
            settings.typing_seconds,
            (v) => patchPace({ typing_seconds: v }),
            0,
            60,
            'sf.settings.typingHelp',
          )}
          {numberField(
            'sf-delay-min',
            'sf.settings.delayMin',
            settings.delay_min_seconds,
            (v) => patchPace({ delay_min_seconds: v }),
            0,
            3600,
            'sf.settings.delayHelp',
          )}
          {numberField(
            'sf-delay-max',
            'sf.settings.delayMax',
            settings.delay_max_seconds,
            (v) => patchPace({ delay_max_seconds: v }),
            0,
            3600,
            'sf.settings.delayMaxHelp',
          )}
          {numberField(
            'sf-batch-size',
            'sf.settings.batchSize',
            settings.batch_size,
            (v) => patchPace({ batch_size: Math.max(1, Math.round(v)) }),
            1,
            10000,
            'sf.settings.batchSizeHelp',
          )}
          {numberField(
            'sf-rest',
            'sf.settings.rest',
            settings.rest_seconds,
            (v) => patchPace({ rest_seconds: v }),
            0,
            86400,
            'sf.settings.restHelp',
          )}
        </div>
        {settings.delay_max_seconds < settings.delay_min_seconds && (
          <Alert
            type="warning"
            showIcon
            message={t('sf.need.delay')}
            style={{ marginTop: 14 }}
          />
        )}
        <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 16 }}>
          <Space align="start" size={10}>
            <Switch
              aria-label={t('sf.settings.checkNumbers')}
              checked={settings.check_numbers}
              disabled={readOnly}
              onChange={(checked) => patchSettings({ check_numbers: checked })}
            />
            <span>
              <strong>{t('sf.settings.checkNumbers')}</strong>
              <div style={{ fontSize: 12, color: '#5c6f76' }}>
                {t('sf.settings.checkNumbersHelp')}
              </div>
            </span>
          </Space>
          <Space align="start" size={10}>
            <Switch
              aria-label={t('sf.settings.dedupe')}
              checked={settings.dedupe}
              disabled={readOnly}
              onChange={(checked) => patchSettings({ dedupe: checked })}
            />
            <span>
              <strong>{t('sf.settings.dedupe')}</strong>
              <div style={{ fontSize: 12, color: '#5c6f76' }}>
                {t('sf.settings.dedupeHelp')}
              </div>
            </span>
          </Space>
        </Space>
        <p style={{ margin: '16px 0 0', fontSize: 13.5, lineHeight: 1.6, color: '#42565e' }}>
          <strong>
            {effectiveRecipients.length === 0
              ? `${t('sf.estimate.label')}: ${t('sf.recipients.empty')}`
              : `${t('sf.estimate.label')}: ${t('sf.estimate.value', {
                  time: formatDuration(t, shownEstimate),
                  count: effectiveRecipients.length,
                })}${estimating ? ` · ${t('sf.estimate.calculating')}` : ''}`}
          </strong>{' '}
          {t('sf.estimate.note')}
        </p>
      </section>

      <div className="sf-optional-head" style={{ borderTop: '1px solid #e3ebed', paddingTop: 18 }}>
        <div className="sf-optional-title">{t('sf.optional.title')}</div>
      </div>
      <Collapse
        className="sf-collapse"
        activeKey={openOptional}
        onChange={(keys) =>
          setOpenOptional(Array.isArray(keys) ? keys.map(String) : [String(keys)])
        }
        items={[
          {
            key: 'schedule',
            label: optionalLabel(t('sf.schedule.title'), [
              ...(settings.scheduled_at
                ? [
                    t('sf.active.schedule', {
                      time: formatDateTime(settings.scheduled_at),
                    }),
                  ]
                : []),
              ...(settings.quiet_hours.enabled
                ? [
                    t('sf.active.quiet', {
                      start: settings.quiet_hours.start_hour,
                      end: settings.quiet_hours.end_hour,
                    }),
                  ]
                : []),
              ...(settings.hourly_limit > 0 || settings.daily_limit > 0
                ? [t('sf.active.limits')]
                : []),
            ]),
            children: (
              <>
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          <Field id="sf-scheduled-at" label={t('sf.schedule.label')}>
            <DatePicker
              id="sf-scheduled-at"
              showTime={{ format: 'HH:mm' }}
              format="YYYY-MM-DD HH:mm"
              placeholder={t('sf.schedule.placeholder')}
              allowClear
              inputReadOnly
              disabled={readOnly}
              value={settings.scheduled_at ? dayjs(settings.scheduled_at) : null}
              disabledDate={(current) =>
                !!current && current.isBefore(dayjs().startOf('day'))
              }
              onChange={(value) =>
                patchSettings({ scheduled_at: value ? value.toISOString() : '' })
              }
              style={{ width: '100%', maxWidth: isPhone ? undefined : 360 }}
            />
            <div style={{ fontSize: 12, color: '#5c6f76', marginTop: 6 }}>
              {t('sf.schedule.help')}
            </div>
          </Field>

          <Space align="start" size={10}>
            <Switch
              aria-label={t('sf.quiet.label')}
              checked={settings.quiet_hours.enabled}
              disabled={readOnly}
              onChange={(checked) =>
                patchSettings({
                  quiet_hours: { ...settings.quiet_hours, enabled: checked },
                })
              }
            />
            <span>
              <strong>{t('sf.quiet.label')}</strong>
              <div style={{ fontSize: 12, color: '#5c6f76' }}>{t('sf.quiet.help')}</div>
            </span>
          </Space>
          <div style={gridStyle}>
            <Field id="sf-quiet-start" label={t('sf.quiet.start')}>
              <Select
                id="sf-quiet-start"
                value={settings.quiet_hours.start_hour}
                disabled={readOnly || !settings.quiet_hours.enabled}
                options={hourOptions}
                onChange={(value) =>
                  patchSettings({
                    quiet_hours: { ...settings.quiet_hours, start_hour: value },
                  })
                }
                style={{ width: '100%' }}
              />
            </Field>
            <Field id="sf-quiet-end" label={t('sf.quiet.end')}>
              <Select
                id="sf-quiet-end"
                value={settings.quiet_hours.end_hour}
                disabled={readOnly || !settings.quiet_hours.enabled}
                options={hourOptions}
                onChange={(value) =>
                  patchSettings({
                    quiet_hours: { ...settings.quiet_hours, end_hour: value },
                  })
                }
                style={{ width: '100%' }}
              />
            </Field>
            <Field id="sf-quiet-tz" label={t('sf.quiet.timezone')}>
              <Select
                id="sf-quiet-tz"
                showSearch
                optionFilterProp="label"
                value={settings.quiet_hours.timezone}
                disabled={readOnly || !settings.quiet_hours.enabled}
                options={timezoneOptions}
                onChange={(value) =>
                  patchSettings({
                    quiet_hours: { ...settings.quiet_hours, timezone: value },
                  })
                }
                style={{ width: '100%' }}
              />
            </Field>
          </div>
          {settings.quiet_hours.enabled &&
            settings.quiet_hours.start_hour === settings.quiet_hours.end_hour && (
              <Alert type="warning" showIcon message={t('sf.need.quietHours')} />
            )}

          <div style={gridStyle}>
            {numberField(
              'sf-hourly-limit',
              'sf.limits.hourly',
              settings.hourly_limit,
              (v) => patchSettings({ hourly_limit: Math.max(0, Math.round(v)) }),
              0,
              100000,
              'sf.limits.hourlyHelp',
            )}
            {numberField(
              'sf-daily-limit',
              'sf.limits.daily',
              settings.daily_limit,
              (v) => patchSettings({ daily_limit: Math.max(0, Math.round(v)) }),
              0,
              1000000,
              'sf.limits.dailyHelp',
            )}
          </div>
        </Space>
              </>
            ),
          },
          {
            key: 'rotation',
            label: optionalLabel(t('sf.rotation.title'), [
              ...(rotationIds.length > 0
                ? [t('sf.active.rotation', { count: rotationIds.length })]
                : []),
              ...(cleanMediaUrls.length > 0 || cleanLinks.length > 0
                ? [t('sf.active.mediaLinks')]
                : []),
            ]),
            children: (
              <>
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          <div style={{ fontSize: 13, color: '#5c6f76' }}>{t('sf.rotation.help')}</div>
          <Field id="sf-rotation-numbers" label={t('sf.rotation.numbers')}>
            <div style={{ fontSize: 12, color: '#5c6f76', marginBottom: 8 }}>
              {t('sf.rotation.numbersHelp')}
            </div>
            {othersLoading ? (
              <Space size={8}>
                <Spin size="small" />
                <Typography.Text type="secondary">
                  {t('sf.rotation.numbersLoading')}
                </Typography.Text>
              </Space>
            ) : othersError ? (
              <Space wrap size={8}>
                <Typography.Text type="danger">{othersError}</Typography.Text>
                <Button
                  size="small"
                  icon={<ReloadOutlined />}
                  onClick={() => void loadOtherInstances()}
                >
                  {t('common.retry')}
                </Button>
              </Space>
            ) : otherInstances.length === 0 ? (
              <Typography.Text type="secondary">
                {t('sf.rotation.numbersEmpty')}
              </Typography.Text>
            ) : (
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                {otherInstances.map((inst) => {
                  const checked = rotationIds.includes(inst.id);
                  return (
                    <div
                      key={inst.id}
                      style={{ padding: '8px 0', borderTop: '1px solid #e7edef' }}
                    >
                      <Checkbox
                        checked={checked}
                        disabled={readOnly}
                        onChange={(e) =>
                          setRotationIds((prev) =>
                            e.target.checked
                              ? [...prev, inst.id]
                              : prev.filter((id) => id !== inst.id),
                          )
                        }
                      >
                        <Space wrap size={[8, 2]}>
                          <Typography.Text strong>{inst.name || inst.id}</Typography.Text>
                          {inst.phone && (
                            <Typography.Text type="secondary">{inst.phone}</Typography.Text>
                          )}
                          <StateTag state={inst.state} detail={inst.detail} />
                        </Space>
                      </Checkbox>
                    </div>
                  );
                })}
                {rotationIds.length > 0 && (
                  <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                    {t('sf.rotation.selected', { count: rotationIds.length })}
                  </Typography.Text>
                )}
              </Space>
            )}
          </Field>

          {urlListField(
            'sf-media-url',
            'sf.rotation.media',
            'sf.rotation.mediaHelp',
            'sf.rotation.mediaPlaceholder',
            'sf.rotation.mediaAdd',
            'sf.rotation.mediaRemove',
            settings.media_urls,
            (values) => patchSettings({ media_urls: values }),
          )}
          {urlListField(
            'sf-link',
            'sf.rotation.links',
            'sf.rotation.linksHelp',
            'sf.rotation.linkPlaceholder',
            'sf.rotation.linkAdd',
            'sf.rotation.linkRemove',
            settings.links,
            (values) => patchSettings({ links: values }),
          )}
        </Space>
              </>
            ),
          },
          {
            key: 'sequence',
            label: optionalLabel(t('sf.sequence.title'), [
              ...(settings.sequence.length > 0
                ? [t('sf.active.sequence', { count: settings.sequence.length })]
                : []),
            ]),
            children: (
              <>
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <div style={{ fontSize: 13, color: '#5c6f76' }}>{t('sf.sequence.help')}</div>
          {settings.sequence.length === 0 && (
            <Typography.Text type="secondary">{t('sf.sequence.empty')}</Typography.Text>
          )}
          {settings.sequence.map((step, idx) => {
            const patchStep = (patch: Partial<BatchSequenceStep>) =>
              patchSettings({
                sequence: settings.sequence.map((item, i) =>
                  i === idx ? { ...item, ...patch } : item,
                ),
              });
            const moveStep = (delta: number) => {
              const next = [...settings.sequence];
              const target = idx + delta;
              if (target < 0 || target >= next.length) return;
              [next[idx], next[target]] = [next[target], next[idx]];
              patchSettings({ sequence: next });
            };
            return (
              <div
                key={idx}
                style={{ padding: '12px 0', borderTop: '1px solid #e7edef' }}
              >
                <Space wrap size={8} style={{ marginBottom: 10 }}>
                  <Typography.Text strong>
                    {t('sf.sequence.step', { n: idx + 1 })}
                  </Typography.Text>
                  <Typography.Text type="secondary">
                    {t(step.type === 'media' ? 'sf.sequence.typeMedia' : 'sf.sequence.typeText')}
                  </Typography.Text>
                  <span style={{ flex: 1 }} />
                  <Button
                    size="small"
                    icon={<ArrowUpOutlined />}
                    aria-label={t('sf.sequence.moveUp')}
                    disabled={readOnly || idx === 0}
                    onClick={() => moveStep(-1)}
                  />
                  <Button
                    size="small"
                    icon={<ArrowDownOutlined />}
                    aria-label={t('sf.sequence.moveDown')}
                    disabled={readOnly || idx === settings.sequence.length - 1}
                    onClick={() => moveStep(1)}
                  />
                  <Button
                    size="small"
                    danger
                    icon={<DeleteOutlined />}
                    aria-label={t('sf.sequence.remove')}
                    disabled={readOnly}
                    onClick={() =>
                      patchSettings({
                        sequence: settings.sequence.filter((_, i) => i !== idx),
                      })
                    }
                  />
                </Space>
                <Space direction="vertical" size={10} style={{ width: '100%' }}>
                  {step.type === 'media' ? (
                    <>
                      <Input
                        id={`sf-step-media-${idx}`}
                        aria-label={t('sf.sequence.mediaPlaceholder')}
                        placeholder={t('sf.sequence.mediaPlaceholder')}
                        value={step.media_url}
                        disabled={readOnly}
                        inputMode="url"
                        autoComplete="off"
                        onChange={(e) => patchStep({ media_url: e.target.value })}
                      />
                      <Input.TextArea
                        id={`sf-step-caption-${idx}`}
                        aria-label={t('sf.sequence.captionPlaceholder')}
                        placeholder={t('sf.sequence.captionPlaceholder')}
                        value={step.text}
                        disabled={readOnly}
                        autoSize={{ minRows: 1, maxRows: 4 }}
                        onChange={(e) => patchStep({ text: e.target.value })}
                      />
                    </>
                  ) : (
                    <Input.TextArea
                      id={`sf-step-text-${idx}`}
                      aria-label={t('sf.sequence.textPlaceholder')}
                      placeholder={t('sf.sequence.textPlaceholder')}
                      value={step.text}
                      disabled={readOnly}
                      autoSize={{ minRows: 2, maxRows: 6 }}
                      onChange={(e) => patchStep({ text: e.target.value })}
                    />
                  )}
                  <div style={{ maxWidth: isPhone ? undefined : 280 }}>
                    {numberField(
                      `sf-step-gap-${idx}`,
                      'sf.sequence.gap',
                      step.gap_seconds,
                      (v) => patchStep({ gap_seconds: Math.max(0, Math.round(v)) }),
                      0,
                      86400,
                      'sf.sequence.gapHelp',
                    )}
                  </div>
                </Space>
              </div>
            );
          })}
          <Space wrap size={8}>
            <Button
              id="sf-sequence-add"
              icon={<PlusOutlined />}
              disabled={readOnly}
              onClick={() =>
                patchSettings({
                  sequence: [
                    ...settings.sequence,
                    { type: 'text', text: '', media_url: '', gap_seconds: 5 },
                  ],
                })
              }
            >
              {t('sf.sequence.addText')}
            </Button>
            <Button
              icon={<PlusOutlined />}
              disabled={readOnly}
              onClick={() =>
                patchSettings({
                  sequence: [
                    ...settings.sequence,
                    { type: 'media', text: '', media_url: '', gap_seconds: 5 },
                  ],
                })
              }
            >
              {t('sf.sequence.addMedia')}
            </Button>
          </Space>
        </Space>
              </>
            ),
          },
          {
            key: 'safety',
            label: optionalLabel(t('sf.safety.title'), [
              ...(settings.auto_delete_seconds > 0 ||
              settings.retry_count > 0 ||
              settings.auto_stop_fail_percent > 0
                ? [t('sf.active.safety')]
                : []),
            ]),
            children: (
              <>
        <div style={gridStyle}>
          {numberField(
            'sf-auto-delete',
            'sf.safety.autoDelete',
            settings.auto_delete_seconds,
            (v) => patchSettings({ auto_delete_seconds: Math.max(0, Math.round(v)) }),
            0,
            604800,
            'sf.safety.autoDeleteHelp',
          )}
          {numberField(
            'sf-retry-count',
            'sf.safety.retryCount',
            settings.retry_count,
            (v) => patchSettings({ retry_count: Math.max(0, Math.round(v)) }),
            0,
            10,
            'sf.safety.retryCountHelp',
          )}
          {numberField(
            'sf-retry-delay',
            'sf.safety.retryDelay',
            settings.retry_delay_seconds,
            (v) => patchSettings({ retry_delay_seconds: Math.max(0, Math.round(v)) }),
            0,
            86400,
            'sf.safety.retryDelayHelp',
          )}
          {numberField(
            'sf-auto-stop-percent',
            'sf.safety.autoStopPercent',
            settings.auto_stop_fail_percent,
            (v) => patchSettings({ auto_stop_fail_percent: Math.max(0, Math.min(100, v)) }),
            0,
            100,
            'sf.safety.autoStopPercentHelp',
          )}
          {numberField(
            'sf-auto-stop-min',
            'sf.safety.autoStopMin',
            settings.auto_stop_min_sent,
            (v) => patchSettings({ auto_stop_min_sent: Math.max(1, Math.round(v)) }),
            1,
            100000,
            'sf.safety.autoStopMinHelp',
          )}
        </div>
              </>
            ),
          },
          {
            key: 'advanced',
            label: optionalLabel(t('sf.advanced.title'), [
              ...(advancedOnCount > 0
                ? [t('sf.active.advanced', { count: advancedOnCount })]
                : []),
            ]),
            children: (
              <>
      <AdvancedOptionsCard
        settings={settings}
        patch={patchSettings}
        readOnly={readOnly}
        isPhone={isPhone}
      />

              </>
            ),
          },
        ]}
      />

      <section style={{ borderTop: '1px solid #e3ebed', paddingTop: 18, width: '100%' }}>
        <h3 style={{ margin: '0 0 4px', fontSize: 16 }}>{t('sf.step4.title')}</h3>
        <p style={{ margin: '0 0 16px', fontSize: 13, color: '#5c6f76', lineHeight: 1.55 }}>{t('sf.step4.sub')}</p>
        <Space direction="vertical" size={20} style={{ width: '100%' }}>
          <div>
            <Typography.Text strong style={{ fontSize: 14.5 }}>
              {t('sf.preview.title')}
            </Typography.Text>
            <div style={{ marginTop: 10 }}>
        {effectiveRecipients.length === 0 ||
        (settings.kind === 'text' &&
          cleanTemplates.length === 0 &&
          cleanSequence.length === 0 &&
          !Object.values(settings.language_messages).some((v) => v.trim())) ? (
          <Typography.Text type="secondary">{t('sf.preview.empty')}</Typography.Text>
        ) : (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <Typography.Text type="secondary" style={{ fontSize: 13 }}>
              {[
                t(KIND_LABEL[settings.kind]),
                settings.segment_label.trim(),
                settings.ab_test ? t('sf.abTest') : '',
                settings.require_approval ? t('sf.requireApproval') : '',
              ]
                .filter(Boolean)
                .join(' · ')}
            </Typography.Text>
            {settings.kind === 'poll' && settings.poll.question.trim() && (
              <div style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                <strong>{settings.poll.question.trim()}</strong>
                {settings.poll.options
                  .map((o) => o.trim())
                  .filter(Boolean)
                  .map((option, idx) => (
                    <div key={idx} style={{ color: '#5c6f76', fontSize: 13 }}>
                      {idx + 1}. {option}
                    </div>
                  ))}
              </div>
            )}
            {settings.kind === 'voice' && settings.voice_url.trim() && (
              <Typography.Text type="secondary" style={{ wordBreak: 'break-all' }}>
                {settings.voice_url.trim()}
              </Typography.Text>
            )}
            {settings.kind === 'sticker' && settings.sticker_url.trim() && (
              <Typography.Text type="secondary" style={{ wordBreak: 'break-all' }}>
                {settings.sticker_url.trim()}
              </Typography.Text>
            )}
            {settings.kind === 'location' && (
              <Typography.Text type="secondary">
                {settings.location.name.trim()
                  ? `${settings.location.name.trim()} · `
                  : ''}
                {settings.location.lat}, {settings.location.lng}
                {settings.location.address.trim()
                  ? ` · ${settings.location.address.trim()}`
                  : ''}
              </Typography.Text>
            )}
            {settings.kind === 'contact' && settings.contact.name.trim() && (
              <Typography.Text type="secondary">
                {settings.contact.name.trim()} · {settings.contact.phone}
              </Typography.Text>
            )}
            {settings.kind === 'status' && settings.status.text.trim() && (
              <div style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                {settings.status.text.trim()}
              </div>
            )}
            {cleanSequence.length > 0 && (
              <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                {t('sf.preview.sequence', { count: cleanSequence.length })}
              </Typography.Text>
            )}
            {effectiveRecipients.slice(0, 3).map((recipient, idx) => {
              const link =
                cleanLinks.length > 0 ? cleanLinks[idx % cleanLinks.length] : undefined;
              const media =
                cleanMediaUrls.length > 0
                  ? cleanMediaUrls[idx % cleanMediaUrls.length]
                  : undefined;
              return (
                <div
                  key={`${recipient.phone}-${idx}`}
                  style={{ padding: '10px 0', borderTop: '1px solid #e7edef' }}
                >
                  <div style={{ fontSize: 12, color: '#5c6f76', marginBottom: 4 }}>
                    {t('sf.preview.to', { phone: recipient.phone })}
                    {recipient.name ? ` · ${recipient.name}` : ''}
                  </div>
                  {cleanSequence.length > 0 ? (
                    <Space direction="vertical" size={6} style={{ width: '100%' }}>
                      {cleanSequence.map((step, stepIdx) => (
                        <div
                          key={stepIdx}
                          style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}
                        >
                          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                            {t('sf.sequence.step', { n: stepIdx + 1 })} ·{' '}
                            {t(
                              step.type === 'media'
                                ? 'sf.sequence.typeMedia'
                                : 'sf.sequence.typeText',
                            )}
                            {step.gap_seconds > 0
                              ? ` · ${formatDuration(t, step.gap_seconds)}`
                              : ''}
                          </Typography.Text>
                          <div>
                            {step.type === 'media' && step.media_url
                              ? t('sf.preview.media', { url: step.media_url })
                              : ''}
                            {step.text
                              ? `${step.type === 'media' && step.media_url ? '\n' : ''}${renderTemplate(step.text, recipient, false, link)}`
                              : ''}
                          </div>
                        </div>
                      ))}
                    </Space>
                  ) : cleanTemplates.length > 0 ||
                    settings.language_messages.en.trim() ? (
                    <div style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                      {settings.ab_test && cleanTemplates.length > 1 && (
                        <div style={{ fontWeight: 700, marginBottom: 4 }}>
                          {idx % 2 === 0 ? 'A' : 'B'}
                        </div>
                      )}
                      <div>
                        {renderTemplate(
                          settings.ab_test && cleanTemplates.length > 1
                            ? cleanTemplates[idx % 2]
                            : cleanTemplates.length > 0
                              ? cleanTemplates[idx % cleanTemplates.length]
                              : settings.language_messages.en.trim(),
                          recipient,
                          false,
                          link,
                        )}
                      </div>
                    </div>
                  ) : null}
                  {cleanSequence.length === 0 && media && (
                    <div
                      style={{
                        fontSize: 12.5,
                        color: '#5c6f76',
                        marginTop: 6,
                        wordBreak: 'break-all',
                      }}
                    >
                      {t('sf.preview.media', { url: media })}
                    </div>
                  )}
                </div>
              );
            })}
          </Space>
        )}
            </div>
          </div>

          <div>
            <Typography.Text strong style={{ fontSize: 14.5 }}>
              {t('sf.test.title')}
            </Typography.Text>
            <div style={{ marginTop: 10 }}>
        <div style={{ fontSize: 13, color: '#5c6f76', marginBottom: 12 }}>
          {t('sf.test.help')}
        </div>
        <Space wrap size={10} align="end">
          <Field id="sf-test-phone" label={t('sf.test.phoneLabel')}>
            <Input
              id="sf-test-phone"
              placeholder={t('sf.test.phonePlaceholder')}
              value={testPhone}
              disabled={readOnly}
              inputMode="tel"
              autoComplete="tel"
              onChange={(e) => setTestPhone(e.target.value)}
              onPressEnter={() => void sendTest()}
              style={{ width: isPhone ? '100%' : 240 }}
            />
          </Field>
          {instance.phone && testPhone.trim() === '' && (
            <Button
              disabled={readOnly}
              onClick={() => setTestPhone(instance.phone ?? '')}
            >
              {t('sf.test.useMine', { phone: instance.phone })}
            </Button>
          )}
          <Button
            icon={<SendOutlined />}
            loading={testBusy}
            disabled={readOnly}
            onClick={() => void sendTest()}
          >
            {t('sf.test.button')}
          </Button>
        </Space>
            </div>
          </div>

          <div>
            <Typography.Text strong style={{ fontSize: 14.5 }}>
              {t('sf.check.title')}
            </Typography.Text>
            {/* Jaanch suchi saada shabdon me: jo tayyar hai wo
                aam pankti, jo baaki hai wo button — dabate hi
                usi field par le jaata hai. Tick-gole nahi. */}
            <div style={{ marginTop: 10, display: 'flex', flexDirection: 'column', gap: 7, fontSize: 13.5 }}>
              {checklist.map((item) =>
                item.ok ? (
                  <div key={item.text} style={{ color: '#42565e' }}>
                    {item.text}
                  </div>
                ) : (
                  <div key={item.text}>
                    {item.problem ? (
                      <button
                        type="button"
                        onClick={() => item.problem && jumpToProblem(item.problem)}
                        style={{
                          font: 'inherit',
                          fontWeight: 700,
                          textDecoration: 'underline',
                          textUnderlineOffset: 3,
                          background: 'none',
                          border: 0,
                          padding: 0,
                          cursor: 'pointer',
                          textAlign: 'left',
                          color: '#b42318',
                        }}
                      >
                        {item.text}
                      </button>
                    ) : (
                      <span style={{ fontWeight: 700, textDecoration: 'underline', textUnderlineOffset: 3, color: '#b42318' }}>
                        {item.text}
                      </span>
                    )}
                  </div>
                ),
              )}
              <div style={{ fontSize: 13, color: '#5c6f76' }}>
                {checklistReady ? t('sf.check.ready') : t('sf.check.missing')}
              </div>
            </div>
          </div>

          <SavePresetControl
            apiKey={apiKey}
            readOnly={readOnly}
            isPhone={isPhone}
            presetName={settings.preset_name}
            onPresetName={(preset_name) => patchSettings({ preset_name })}
            messages={cleanTemplates}
            settings={payloadSettings}
            onSaved={() => setPresetRefreshKey((key) => key + 1)}
          />

          {formProblem && (
            <Alert type="error" showIcon message={t(formProblem)} />
          )}
        </Space>
      </section>
    </Space>

      {/* Ek hi Start batch — chipki patti me, Space ke bahar taaki
          sticky asal me chipke (Space ka dabba use bandh deta tha).
          Kitne log, kitna samay aur shuru button hamesha haath ke
          paas, chahe form kitna bhi lamba ho; form ke andar dusra
          button grahak ko confuse karta tha. */}
      <div className="sf-action-bar" style={{ marginTop: 16 }}>
        <div className="sf-action-summary">
          {effectiveRecipients.length > 0
            ? t('sf.bar.summary', {
                count: effectiveRecipients.length,
                time: formatDuration(t, shownEstimate),
              })
            : t('sf.bar.empty')}
          <small>{t('sf.start.optInNote')}</small>
        </div>
        <Button
          type="primary"
          size="large"
            disabled={readOnly}
          onClick={tryStart}
        >
          {t(settings.scheduled_at ? 'sf.start.scheduleButton' : 'sf.start.button')}
        </Button>
      </div>
    </>
  );

  const batchesTab = (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card
        title={t('sf.batches.title')}
        extra={
          <Button
            icon={<ReloadOutlined />}
            loading={batchesLoading}
            onClick={() => void refreshBatches()}
          >
            {t('common.refresh')}
          </Button>
        }
      >
        {batchesError && batches.length === 0 ? (
          <div className="wx-empty">
            <div className="wx-empty-title">{t('sf.batches.loadFailed')}</div>
            <p className="wx-empty-text">{batchesError}</p>
            <Button icon={<ReloadOutlined />} onClick={() => void refreshBatches()}>
              {t('common.retry')}
            </Button>
          </div>
        ) : batchesLoading && batches.length === 0 ? (
          <div style={{ textAlign: 'center', padding: 32 }}>
            <Spin />
          </div>
        ) : batches.length === 0 ? (
          <div className="wx-empty">
            <div className="wx-empty-title">{t('sf.batches.emptyTitle')}</div>
            <p className="wx-empty-text">{t('sf.batches.emptyText')}</p>
            <Button
              type="primary"
              icon={<PlusOutlined />}
              onClick={() => setTab('new')}
            >
              {t('sf.batches.createFirst')}
            </Button>
          </div>
        ) : (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            {batches.map((batch) => {
              const done = (batch.sent ?? 0) + (batch.failed ?? 0) + (batch.skipped ?? 0);
              const percent =
                batch.total > 0 ? Math.min(100, Math.round((done / batch.total) * 100)) : 0;
              return (
                <div
                  key={batch.id}
                  style={{
                    padding: '12px 0 12px 12px',
                    borderTop: '1px solid #e7edef',
                    borderLeft: `3px solid ${selectedId === batch.id ? '#0e7c86' : 'transparent'}`,
                  }}
                >
                  <Space wrap size={[10, 6]} style={{ width: '100%' }}>
                    <Typography.Text strong>{batch.name || batch.id}</Typography.Text>
                    {batchStatusTag(batch.status)}
                    {batch.created_at && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('sf.col.created')}: {formatDateTime(batch.created_at)}
                      </Typography.Text>
                    )}
                    {typeof batch.estimate_seconds === 'number' && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('sf.col.estimate')}: {formatDuration(t, batch.estimate_seconds)}
                      </Typography.Text>
                    )}
                  </Space>
                  {batchMetaLines(batch)}
                  <Progress
                    percent={percent}
                    size="small"
                    status={
                      normalizeStatus(batch.status) === 'failed' ? 'exception' : undefined
                    }
                    style={{ margin: '8px 0 4px' }}
                  />
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      flexWrap: 'wrap',
                      gap: 10,
                      alignItems: 'center',
                    }}
                  >
                    {countBoxes(batch)}
                    {batchButtons(batch)}
                  </div>
                </div>
              );
            })}
          </Space>
        )}
      </Card>

      <Card
        title={t('sf.report.title')}
        extra={
          detail ? (
            <Space wrap size={8}>
              <Typography.Text strong>{detail.name || detail.id}</Typography.Text>
              {batchStatusTag(detail.status)}
            </Space>
          ) : undefined
        }
      >
        {!selectedId ? (
          <Typography.Text type="secondary">{t('sf.report.empty')}</Typography.Text>
        ) : detailLoading && !detail ? (
          <div style={{ textAlign: 'center', padding: 32 }}>
            <Spin />
          </div>
        ) : detailError && !detail ? (
          <div className="wx-empty">
            <div className="wx-empty-title">{t('sf.report.loadFailed')}</div>
            <p className="wx-empty-text">{detailError}</p>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => selectedId && void loadDetail(selectedId)}
            >
              {t('common.retry')}
            </Button>
          </div>
        ) : detail ? (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            {countBoxes(detail)}
            {batchMetaLines(detail)}
            {batchButtons(detail)}
            <BatchResults batch={detail} />
            <LinkClicksPanel
              clicks={clicks}
              total={clicksTotal}
              loading={clicksLoading}
              error={clicksError}
              onRetry={() => selectedId && void loadClicks(selectedId)}
            />
            <BatchAuditPanel
              entries={auditEntries}
              loading={auditLoading}
              error={auditError}
              onRetry={() => selectedId && void loadAudit(selectedId)}
            />
            <Input
              allowClear
              prefix={<SearchOutlined style={{ color: '#8fa9ae' }} />}
              aria-label={t('sf.report.searchPlaceholder')}
              placeholder={t('sf.report.searchPlaceholder')}
              value={reportSearch}
              onChange={(e) => setReportSearch(e.target.value)}
              style={{ maxWidth: 320 }}
            />
            <Table<BatchRecipient>
              rowKey={(r, idx) => r.id || `${r.phone}-${idx}`}
              dataSource={reportRecipients}
              pagination={TABLE_PAGINATION}
              scroll={{ x: 760 }}
              locale={{ emptyText: t('sf.report.noRecipients') }}
              columns={[
                { title: t('common.number'), dataIndex: 'phone', width: 160 },
                {
                  title: t('common.name'),
                  dataIndex: 'name',
                  render: (value?: string) => value || '—',
                },
                {
                  title: t('common.status'),
                  dataIndex: 'status',
                  width: 150,
                  render: (value: string) => recipientStatusTag(value),
                },
                {
                  title: t('sf.col.variant'),
                  dataIndex: 'variant',
                  width: 90,
                  render: (value?: string | null) =>
                    value ? (
                      <strong>{value}</strong>
                    ) : (
                      '—'
                    ),
                },
                {
                  title: t('sf.col.error'),
                  dataIndex: 'error',
                  render: (value?: string | null) => value || '—',
                },
                {
                  title: t('sf.col.sentAt'),
                  dataIndex: 'sent_at',
                  width: 180,
                  render: (value?: string | null) =>
                    value ? formatDateTime(value) : '—',
                },
              ]}
            />
          </Space>
        ) : null}
      </Card>
    </Space>
  );

  const optoutsTab = (
    <Card
      title={t('sf.optouts.title')}
      extra={
        <Button
          icon={<ReloadOutlined />}
          loading={optoutsLoading}
          onClick={() => void refreshOptouts()}
        >
          {t('common.refresh')}
        </Button>
      }
    >
      <div style={{ fontSize: 13, color: '#5c6f76', marginBottom: 14 }}>
        {t('sf.optouts.help')}
      </div>
      <Space wrap size={10} align="end" style={{ marginBottom: 16 }}>
        <Field id="sf-optout-phone" label={t('sf.optouts.addLabel')}>
          <Input
            id="sf-optout-phone"
            placeholder={t('sf.optouts.placeholder')}
            value={optoutPhone}
            disabled={readOnly}
            inputMode="tel"
            onChange={(e) => setOptoutPhone(e.target.value)}
            onPressEnter={() => void addOptout()}
            style={{ width: isPhone ? '100%' : 260 }}
          />
        </Field>
        <Button
          type="primary"
          icon={<PlusOutlined />}
          loading={optoutBusy}
          disabled={readOnly}
          onClick={() => void addOptout()}
        >
          {t('sf.optouts.add')}
        </Button>
      </Space>
      {optoutsError && optouts.length === 0 ? (
        <div className="wx-empty">
          <div className="wx-empty-title">{t('sf.optouts.loadFailed')}</div>
          <p className="wx-empty-text">{optoutsError}</p>
          <Button icon={<ReloadOutlined />} onClick={() => void refreshOptouts()}>
            {t('common.retry')}
          </Button>
        </div>
      ) : (
        <>
          {optouts.length > 5 && (
            <Input
              allowClear
              prefix={<SearchOutlined style={{ color: '#8fa9ae' }} />}
              aria-label={t('sf.optouts.searchPlaceholder')}
              placeholder={t('sf.optouts.searchPlaceholder')}
              value={optoutSearch}
              onChange={(e) => setOptoutSearch(e.target.value)}
              style={{ maxWidth: 320, marginBottom: 12 }}
            />
          )}
          <Table<Optout>
            rowKey={(o) => o.id || o.phone}
            loading={optoutsLoading}
            dataSource={visibleOptouts}
            pagination={TABLE_PAGINATION}
            scroll={{ x: 520 }}
            locale={{
              emptyText: (
                <div className="wx-empty">
                  <div className="wx-empty-title">{t('sf.optouts.emptyTitle')}</div>
                  <p className="wx-empty-text">{t('sf.optouts.emptyText')}</p>
                </div>
              ),
            }}
            columns={[
              { title: t('common.number'), dataIndex: 'phone', width: 200 },
              {
                title: t('sf.optouts.colAdded'),
                dataIndex: 'created_at',
                render: (value?: string | null) =>
                  value ? formatDateTime(value) : '—',
              },
              {
                title: t('common.action'),
                width: 140,
                render: (_, optout) =>
                  readOnly ? null : (
                    <Popconfirm
                      title={t('sf.optouts.removeConfirmTitle')}
                      description={t('sf.optouts.removeConfirmText', {
                        phone: optout.phone,
                      })}
                      okText={t('sf.optouts.removeOk')}
                      okButtonProps={{ danger: true }}
                      cancelText={t('common.cancel')}
                      onConfirm={() => void removeOptout(optout)}
                    >
                      <Button size="small" danger icon={<DeleteOutlined />}>
                        {t('sf.optouts.remove')}
                      </Button>
                    </Popconfirm>
                  ),
              },
            ]}
          />
        </>
      )}
    </Card>
  );

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <InstanceBar
        backLabel={t('sf.back')}
        onBack={onBack}
        name={instance.name || t('inst.specialFeatures')}
        phone={instance.phone}
        state={instance.state}
        detail={instance.detail}
        apiKey={apiKey}
        instanceId={instance.id}
        hasProfilePhoto={instance.has_profile_photo}
        profilePhotoUpdatedAt={instance.profile_photo_updated_at}
        readOnly={readOnly}
      />

      {readOnly && <Alert type="info" showIcon message={t('chat.readOnly')} />}
      {instance.state !== 'connected' && (
        <Alert
          type="warning"
          showIcon
          message={t('sf.notConnectedTitle')}
          description={t('sf.notConnectedText')}
        />
      )}

      <Tabs
        activeKey={tab}
        onChange={setTab}
        items={[
          { key: 'new', label: t('sf.tab.new'), children: newBatchTab },
          { key: 'batches', label: t('sf.tab.batches'), children: batchesTab },
          { key: 'optouts', label: t('sf.tab.optouts'), children: optoutsTab },
        ]}
      />

      <EditBatchModal
        batch={editBatch}
        baseSettings={payloadSettings}
        apiKey={apiKey}
        readOnly={readOnly}
        onClose={() => setEditBatch(null)}
        onSaved={(updated) => {
          setBatches((prev) =>
            prev.map((b) => (b.id === updated.id ? { ...b, ...updated } : b)),
          );
          setDetail((prev) =>
            prev && prev.id === updated.id ? { ...prev, ...updated } : prev,
          );
          void refreshBatches(true);
          if (selectedId === updated.id) void loadDetail(updated.id, true);
        }}
      />

      <Modal
        className="wx-risk-modal"
        title={t('sf.start.confirmTitle')}
        open={confirmOpen}
        onCancel={() => setConfirmOpen(false)}
        onOk={() => void startBatch()}
        okText={t('sf.start.confirmOk')}
        cancelText={t('common.cancel')}
        confirmLoading={starting}
        width="min(520px, calc(100vw - 32px))"
      >
        <p>
          <RiskTag kind="highRisk" />
        </p>
        <p>
          {t('sf.start.confirmText', {
            count: effectiveRecipients.length,
            instance: instance.name || instance.phone || t('common.instance'),
            time: formatDuration(t, shownEstimate),
          })}
        </p>
        {settings.scheduled_at && (
          <p>
            {t('sf.start.confirmSchedule', {
              time: formatDateTime(settings.scheduled_at),
            })}
          </p>
        )}
        <p>
          {t(KIND_LABEL[settings.kind])}
          {settings.require_approval ? ` · ${t('sf.requireApproval')}` : ''}
        </p>
        {settings.require_approval && <p>{t('sf.requireApproval.help')}</p>}
        <p style={{ fontSize: 12, color: '#5c6f76' }}>{t('sf.start.optInNote')}</p>
      </Modal>
    </Space>
  );
}
