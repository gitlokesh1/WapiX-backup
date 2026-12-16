import { useCallback, useEffect, useRef, useState } from 'react';
import {
  App,
  Button,
  Card,
  Col,
  Collapse,
  DatePicker,
  Dropdown,
  Empty,
  Input,
  InputNumber,
  Modal,
  Pagination,
  Radio,
  Row,
  Select,
  Skeleton,
  Space,
  Switch,
  Table,
  Typography,
  type MenuProps,
} from 'antd';
import {
  CheckOutlined,
  CopyOutlined,
  CrownOutlined,
  DeleteOutlined,
  DesktopOutlined,
  DisconnectOutlined,
  EllipsisOutlined,
  EyeOutlined,
  KeyOutlined,
  LogoutOutlined,
  MobileOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons';
import type { Dayjs } from 'dayjs';
import {
  adminApi,
  type AdminCustomerApiKey,
  type AdminCustomerSession,
  type AdminInstance,
  type AdminMessage,
  type AdminOverview,
  type AuditEntry,
  type Customer,
  type CustomerFilters,
  type Plan,
  type PlanPrices,
  type QueueState,
  type ApiError,
  type SubscriptionStatus,
  type ViewAsResult,
  type WebhookDelivery,
} from '../api';
import { serverCodeKey, useI18n, type MessageKey, type Translate } from '../i18n';
import { Field, RiskTag, StateTag, StatusTag, TABLE_PAGINATION, planDisplayName, useIsPhone } from '../ui';

// Admin panel — customer, plan, saare instance, sandesh, kataar,
// webhook delivery, ghoshna, setting, keemat, audit aur backup.
// Ye hissa sirf gupt raaste se hue admin login par khulta hai;
// customer ki key/session par server
// 403 dega aur yahan saaf sandesh dikhega. (docs/architecture.md 3.8, 6)

const statusTag: Record<SubscriptionStatus, { color: string; label: MessageKey }> = {
  active: { color: 'success', label: 'admin.sub.active' },
  grace: { color: 'gold', label: 'admin.sub.grace' },
  suspended: { color: 'error', label: 'admin.sub.suspended' },
  cancelled: { color: 'default', label: 'admin.sub.cancelled' },
};

// Admin ke 6 hisse — shirshak ke liye naam yahan se milta hai.
const adminSections: { key: string; label: MessageKey; intro: MessageKey }[] = [
  { key: 'overview', label: 'admin.tab.overview', intro: 'admin.intro.overview' },
  { key: 'customers', label: 'admin.tab.customers', intro: 'admin.intro.customers' },
  { key: 'instances', label: 'admin.tab.instances', intro: 'admin.intro.instances' },
  { key: 'messages', label: 'admin.tab.messages', intro: 'admin.intro.messages' },
  { key: 'queue', label: 'admin.tab.queue', intro: 'admin.intro.queue' },
  { key: 'system', label: 'admin.tab.system', intro: 'admin.intro.system' },
];

function NoticeText({
  text,
  tone = 'error',
  style,
}: {
  text: string;
  tone?: 'error' | 'warning' | 'success';
  style?: React.CSSProperties;
}) {
  return (
    <p
      role={tone === 'success' ? 'status' : 'alert'}
      style={{
        margin: '0 0 14px',
        fontWeight: 600,
        textDecoration: 'underline',
        color: tone === 'success' ? '#1a7f4b' : tone === 'warning' ? '#8a5a12' : '#b3372c',
        ...style,
      }}
    >
      {text}
    </p>
  );
}

// Lambi ID chhoti karke — poori ID title (hover) me rehti hai.
function shortId(value: string): string {
  const v = value.trim();
  return v.length > 18 ? `${v.slice(0, 8)}…${v.slice(-4)}` : v;
}

type Tri = Record<'en' | 'hi' | 'zh', string>;
const tri = (lang: string, text: Tri) => text[lang as keyof Tri] ?? text.en;

// Audit karvaai ke code -> manushya-bhasha naam, teenon bhasha me.
// Na jaana code shabd-shabd saada karke dikhta hai, kaccha code nahi.
const AUDIT_ACTIONS: Record<string, Tri> = {
  'customer.create': { en: 'Customer created', hi: 'ग्राहक बनाया गया', zh: '已创建客户' },
  'customer.update': { en: 'Customer updated', hi: 'ग्राहक बदला गया', zh: '已更新客户' },
  'customer.email_change': { en: 'Customer email changed', hi: 'ग्राहक का ईमेल बदला गया', zh: '已更改客户邮箱' },
  'customer.delete': { en: 'Customer deleted', hi: 'ग्राहक हटाया गया', zh: '已删除客户' },
  'customer.suspend': { en: 'Customer suspended', hi: 'ग्राहक रोका गया', zh: '已暂停客户' },
  'customer.activate': { en: 'Customer activated', hi: 'ग्राहक चालू किया गया', zh: '已启用客户' },
  'customer.reset_password': { en: 'Customer password reset', hi: 'ग्राहक का पासवर्ड रीसेट किया गया', zh: '已重置客户密码' },
  'customer.password_change': { en: 'Customer changed their password', hi: 'ग्राहक ने अपना पासवर्ड बदला', zh: '客户更改了自己的密码' },
  'customer.profile_update': { en: 'Customer updated their profile', hi: 'ग्राहक ने अपनी प्रोफ़ाइल बदली', zh: '客户更新了自己的资料' },
  'customer.view_as': { en: 'Viewed as customer', hi: 'ग्राहक के रूप में देखा गया', zh: '以客户身份查看' },
  'customer.rate_limit': { en: 'Customer rate limit changed', hi: 'ग्राहक की दर-सीमा बदली गई', zh: '已更改客户速率限制' },
  'customer.instance_limit': { en: 'Customer instance limit changed', hi: 'ग्राहक की इंस्टेंस सीमा बदली गई', zh: '已更改客户实例限额' },
  'customer.export_csv': { en: 'Customer list exported (CSV)', hi: 'ग्राहक सूची निर्यात की गई (CSV)', zh: '已导出客户列表（CSV）' },
  'customer.api_key_revoke': { en: 'Customer API key revoked', hi: 'ग्राहक की API कुंजी बंद की गई', zh: '已吊销客户 API 密钥' },
  'customer.api_keys_revoke_all': { en: 'All customer API keys revoked', hi: 'ग्राहक की सभी API कुंजियाँ बंद की गईं', zh: '已吊销客户全部 API 密钥' },
  'customer.session_revoke': { en: 'Customer session closed', hi: 'ग्राहक का सेशन बंद किया गया', zh: '已关闭客户会话' },
  'customer.sessions_revoke_all': { en: 'All customer sessions closed', hi: 'ग्राहक के सभी सेशन बंद किए गए', zh: '已关闭客户全部会话' },
  'instance.disconnect': { en: 'Instance disconnected', hi: 'इंस्टेंस डिस्कनेक्ट किया गया', zh: '已断开实例连接' },
  'instance.restart': { en: 'Instance restarted', hi: 'इंस्टेंस रीस्टार्ट किया गया', zh: '已重启实例' },
  'instance.logout': { en: 'Instance logged out', hi: 'इंस्टेंस लॉगआउट किया गया', zh: '已退出实例登录' },
  'instance.delete': { en: 'Instance deleted', hi: 'इंस्टेंस हटाया गया', zh: '已删除实例' },
  'queue.pause': { en: 'Sending queue paused', hi: 'भेजने की कतार रोकी गई', zh: '已暂停发送队列' },
  'queue.resume': { en: 'Sending queue resumed', hi: 'भेजने की कतार फिर चलाई गई', zh: '已恢复发送队列' },
  'announcement.set': { en: 'Announcement set', hi: 'घोषणा लगाई गई', zh: '已设置公告' },
  'announcement.delete': { en: 'Announcement removed', hi: 'घोषणा हटाई गई', zh: '已移除公告' },
  'settings.update': { en: 'Settings changed', hi: 'सेटिंग बदली गई', zh: '已更改设置' },
  'plan_prices.update': { en: 'Plan prices changed', hi: 'प्लान की कीमतें बदली गईं', zh: '已更改套餐价格' },
  'backup.download': { en: 'Backup downloaded', hi: 'बैकअप डाउनलोड किया गया', zh: '已下载备份' },
};

function auditActionText(action: string, lang: string): string {
  const known = AUDIT_ACTIONS[action];
  if (known) return tri(lang, known);
  const words = action.replace(/[._]+/g, ' ').trim();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : action;
}

const AUDIT_TARGETS: Record<string, Tri> = {
  customers: { en: 'Customer list', hi: 'ग्राहक सूची', zh: '客户列表' },
  queue: { en: 'Sending queue', hi: 'भेजने की कतार', zh: '发送队列' },
  announcement: { en: 'Announcement', hi: 'घोषणा', zh: '公告' },
  settings: { en: 'Settings', hi: 'सेटिंग', zh: '设置' },
  plan_prices: { en: 'Plan prices', hi: 'प्लान की कीमतें', zh: '套餐价格' },
  backup: { en: 'Backup', hi: 'बैकअप', zh: '备份' },
};

function auditTargetText(target: string, lang: string): string {
  if (!target) return '—';
  const known = AUDIT_TARGETS[target];
  return known ? tri(lang, known) : shortId(target);
}

function auditActorText(actor: string, lang: string): string {
  if (actor === 'admin-key')
    return tri(lang, { en: 'Admin key', hi: 'एडमिन कुंजी', zh: '管理员密钥' });
  return shortId(actor);
}

// Audit detail ke key=value jode -> "Naam: mulya · ..." saada roop.
// Naam/title jaise mulya me jagah (space) ho sakti hai, isliye sirf
// jaane-pehchaane key par hi kaat-te hain.
const DETAIL_LABELS: Record<string, Tri> = {
  name: { en: 'Name', hi: 'नाम', zh: '名称' },
  email: { en: 'Email', hi: 'ईमेल', zh: '邮箱' },
  plan: { en: 'Plan', hi: 'प्लान', zh: '套餐' },
  subscription_status: { en: 'Subscription', hi: 'सदस्यता', zh: '订阅状态' },
  status: { en: 'Status', hi: 'स्थिति', zh: '状态' },
  count: { en: 'Count', hi: 'गिनती', zh: '数量' },
  filters: { en: 'Filters', hi: 'छँटाई', zh: '筛选' },
  q: { en: 'Search', hi: 'खोज', zh: '搜索' },
  expiry: { en: 'Expiry', hi: 'समाप्ति', zh: '到期' },
  sessions_revoked: { en: 'Sessions closed', hi: 'बंद सेशन', zh: '已关闭会话' },
  api_keys_revoked: { en: 'API keys revoked', hi: 'बंद API कुंजियाँ', zh: '已吊销 API 密钥' },
  key_id: { en: 'Key', hi: 'कुंजी', zh: '密钥' },
  session_id: { en: 'Session', hi: 'सेशन', zh: '会话' },
  customer_id: { en: 'Customer', hi: 'ग्राहक', zh: '客户' },
  already_revoked: { en: 'Already revoked', hi: 'पहले से बंद थी', zh: '此前已吊销' },
  revoked: { en: 'Revoked', hi: 'बंद की गईं', zh: '已吊销数量' },
  requests_per_minute: { en: 'Requests per minute', hi: 'प्रति मिनट अनुरोध', zh: '每分钟请求数' },
  messages_per_minute: { en: 'Messages per minute', hi: 'प्रति मिनट संदेश', zh: '每分钟消息数' },
  custom_instance_limit: { en: 'Custom instance limit', hi: 'विशेष इंस्टेंस सीमा', zh: '自定义实例限额' },
  paused: { en: 'Paused', hi: 'रुकी हुई', zh: '已暂停' },
  active: { en: 'Active', hi: 'चालू', zh: '启用' },
  title: { en: 'Title', hi: 'शीर्षक', zh: '标题' },
  send_interval_ms: { en: 'Send interval (ms)', hi: 'भेजने का अंतराल (ms)', zh: '发送间隔（毫秒）' },
  signup_enabled: { en: 'Signups open', hi: 'साइनअप खुले', zh: '开放注册' },
  maintenance_mode: { en: 'Maintenance mode', hi: 'रखरखाव मोड', zh: '维护模式' },
  rows: { en: 'Rows', hi: 'पंक्तियाँ', zh: '行数' },
  sha256: { en: 'Checksum', hi: 'चेकसम', zh: '校验和' },
  starter: { en: 'Starter', hi: 'Starter', zh: 'Starter' },
  growth: { en: 'Growth', hi: 'Growth', zh: 'Growth' },
  business: { en: 'Business', hi: 'Business', zh: 'Business' },
};

const DETAIL_VALUES: Record<string, Tri> = {
  true: { en: 'Yes', hi: 'हाँ', zh: '是' },
  false: { en: 'No', hi: 'नहीं', zh: '否' },
  null: { en: 'Not set', hi: 'तय नहीं', zh: '未设置' },
  none: { en: 'None', hi: 'कोई नहीं', zh: '无' },
  set: { en: 'Set', hi: 'लगी हुई', zh: '已设置' },
  active: { en: 'Active', hi: 'चालू', zh: '启用中' },
  grace: { en: 'Grace period', hi: 'मोहलत में', zh: '宽限期' },
  suspended: { en: 'Suspended', hi: 'रोकी हुई', zh: '已暂停' },
  cancelled: { en: 'Cancelled', hi: 'रद्द', zh: '已取消' },
  expiring_7: { en: 'Expiring in 7 days', hi: '7 दिन में समाप्त', zh: '7 天内到期' },
  expiring_30: { en: 'Expiring in 30 days', hi: '30 दिन में समाप्त', zh: '30 天内到期' },
  expired: { en: 'Expired', hi: 'समाप्त', zh: '已到期' },
  no_expiry: { en: 'No expiry', hi: 'समाप्ति नहीं', zh: '无到期日' },
  starter: { en: 'Starter', hi: 'Starter', zh: 'Starter' },
  growth: { en: 'Growth', hi: 'Growth', zh: 'Growth' },
  business: { en: 'Business', hi: 'Business', zh: 'Business' },
};

function detailValueText(key: string, value: string, lang: string): string {
  const v = value.trim();
  if (key === 'filters') {
    if (v === 'none') return tri(lang, DETAIL_VALUES.none);
    return v
      .split(/\s+/)
      .map((part) => {
        const eq = part.indexOf('=');
        if (eq < 0) return part;
        const k = part.slice(0, eq);
        const label = DETAIL_LABELS[k] ? tri(lang, DETAIL_LABELS[k]) : k;
        return `${label}: ${detailValueText(k, part.slice(eq + 1), lang)}`;
      })
      .join(', ');
  }
  if (/^null\s/.test(v)) return tri(lang, DETAIL_VALUES.null);
  const known = DETAIL_VALUES[v];
  if (known && key !== 'name' && key !== 'title' && key !== 'email') return tri(lang, known);
  // Sirf ID-jaisa ek-shabd mulya chhota karo; naam/title/email poora.
  if (key === 'name' || key === 'title' || key === 'email' || /\s/.test(v)) return v;
  return /^[A-Za-z0-9_-]{19,}$/.test(v) ? shortId(v) : v;
}

function auditDetailText(detail: string, lang: string): string {
  const text = (detail ?? '').trim();
  if (!text) return '—';
  if (text === 'password reset kiya gaya')
    return tri(lang, {
      en: 'Password was reset',
      hi: 'पासवर्ड रीसेट किया गया',
      zh: '密码已重置',
    });
  const keys = Object.keys(DETAIL_LABELS).join('|');
  const re = new RegExp(`(?:^|\\s)(${keys})=`, 'g');
  const hits: { key: string; keyStart: number; valueStart: number }[] = [];
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    hits.push({ key: m[1], keyStart: m.index + (m[0].startsWith(' ') ? 1 : 0), valueStart: re.lastIndex });
  }
  if (!hits.length || hits[0].keyStart !== 0) {
    // Bina key wala detail — lambi ID chhoti karke, baaki jaisa hai.
    return text.replace(/[0-9a-f]{8}-[0-9a-f-]{27,}/gi, (id) => shortId(id));
  }
  return hits
    .map((hit, i) => {
      const end = i + 1 < hits.length ? hits[i + 1].keyStart : text.length;
      const value = text.slice(hit.valueStart, end).trim();
      return `${tri(lang, DETAIL_LABELS[hit.key])}: ${detailValueText(hit.key, value, lang)}`;
    })
    .join(' · ');
}

// Webhook ghatna ke kacche naam -> manushya-bhasha naam.
const WEBHOOK_EVENTS: Record<string, Tri> = {
  'message.received': { en: 'Message received', hi: 'संदेश आया', zh: '收到消息' },
  'message.sent': { en: 'Message sent', hi: 'संदेश भेजा गया', zh: '消息已发送' },
  'message.failed': { en: 'Message failed', hi: 'संदेश असफल हुआ', zh: '消息发送失败' },
  'instance.connected': { en: 'Instance connected', hi: 'इंस्टेंस जुड़ा', zh: '实例已连接' },
  'instance.disconnected': { en: 'Instance disconnected', hi: 'इंस्टेंस कटा', zh: '实例已断开' },
  'instance.logged_out': { en: 'Instance logged out', hi: 'इंस्टेंस लॉगआउट हुआ', zh: '实例已退出登录' },
  'instance.restricted': { en: 'Instance restricted', hi: 'इंस्टेंस पर रोक लगी', zh: '实例被限制' },
  'instance.link_failed': { en: 'Linking failed', hi: 'लिंक असफल हुआ', zh: '连接失败' },
  'instance.pair_success': { en: 'Number linked', hi: 'नंबर लिंक हुआ', zh: '号码已连接' },
  'instance.stream_replaced': { en: 'Connection replaced', hi: 'कनेक्शन बदल गया', zh: '连接已被替换' },
  'webhook.test': { en: 'Test event', hi: 'जाँच घटना', zh: '测试事件' },
};

function webhookEventText(event: string, lang: string): string {
  const known = WEBHOOK_EVENTS[event];
  if (known) return tri(lang, known);
  const words = event.replace(/[._]+/g, ' ').trim();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : event;
}

// Webhook ki aakhri truti — server ke purane Hinglish vaakya aur
// kacche code saada teen-bhasha paath me; HTTP sthiti bani rehti hai.
function webhookErrorText(error: string, lang: string): string {
  const text = (error ?? '').trim();
  if (!text) return text;
  const status = text.match(/\b([1-5]\d\d)\b/)?.[1];
  if (/^dropped:/i.test(text) || text.includes('queue_full'))
    return tri(lang, {
      en: 'Dropped — the delivery queue was full',
      hi: 'छूट गई — डिलीवरी कतार भरी हुई थी',
      zh: '已丢弃 — 投递队列已满',
    });
  if (/jaw[a]b|response/i.test(text) && status)
    return tri(lang, {
      en: `Your server replied ${status}`,
      hi: `आपके सर्वर ने ${status} जवाब दिया`,
      zh: `您的服务器返回了 ${status}`,
    });
  if (/URL gal[a]t|pata sahi nah[i]|invalid url|unsupported protocol/i.test(text))
    return tri(lang, {
      en: 'The webhook URL is not valid',
      hi: 'वेबहुक URL सही नहीं है',
      zh: 'Webhook URL 无效',
    });
  if (/nah[i] mila|ka pata|no such host|name resolution|dns/i.test(text))
    return tri(lang, {
      en: 'The webhook host could not be found',
      hi: 'वेबहुक होस्ट नहीं मिला',
      zh: '找不到 Webhook 主机',
    });
  if (/timeout|timed out|deadline/i.test(text))
    return tri(lang, {
      en: 'Your server did not reply in time',
      hi: 'आपके सर्वर ने समय पर जवाब नहीं दिया',
      zh: '您的服务器未及时响应',
    });
  if (/connection refused|connect.*refused/i.test(text))
    return tri(lang, {
      en: 'Your server refused the connection',
      hi: 'आपके सर्वर ने कनेक्शन मना कर दिया',
      zh: '您的服务器拒绝了连接',
    });
  if (/certificate|tls|ssl|x509/i.test(text))
    return tri(lang, {
      en: 'The secure connection (TLS) failed',
      hi: 'सुरक्षित कनेक्शन (TLS) असफल हुआ',
      zh: '安全连接（TLS）失败',
    });
  // Baaki truti jaisi hai waisi, bas lambi ID/URL ka shor kam.
  return text.replace(/[0-9a-f]{8}-[0-9a-f-]{27,}/gi, (id) => shortId(id));
}

const MESSAGE_KINDS: Record<string, Tri> = {
  text: { en: 'Text', hi: 'टेक्स्ट', zh: '文本' },
  media: { en: 'Media', hi: 'मीडिया', zh: '媒体' },
  group: { en: 'Group', hi: 'समूह', zh: '群组' },
  status: { en: 'Status', hi: 'स्टेटस', zh: '状态' },
};

function messageKindText(kind: string, lang: string): string {
  const known = MESSAGE_KINDS[kind];
  if (known) return tri(lang, known);
  const words = kind.replace(/[_-]+/g, ' ').trim();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : kind;
}

const PAGE_SIZE = 20;
const PLAN_IDS = ['starter', 'growth', 'business'] as const;

// Aakhri disconnect ka reason + samay — connected par nahi dikhana,
// wahan ye purana shor hoga. (Charan 5)
function lastDisconnectLine(
  inst: AdminInstance,
  t: Translate,
  formatDateTime: (iso: string | null) => string,
) {
  const ld = inst.last_disconnect;
  if (inst.state === 'connected' || !ld) return null;
  const reason = [
    ld.detail,
    ld.reason_code ? t('common.code', { code: ld.reason_code }) : '',
  ]
    .filter(Boolean)
    .join(' · ');
  return (
    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
      {t('common.lastDisconnect')}
      {reason ? `: ${reason}` : ''}
      {ld.at ? ` · ${formatDateTime(ld.at)}` : ''}
    </Typography.Text>
  );
}

// Sandesh ki sthiti — shabd server ke hain (queued/sending/sent/failed),
// na jaana shabd jaisa hai waisa dikhega.
function messageStatusTag(status: string, t: Translate) {
  const map: Record<string, { color: string; label: MessageKey }> = {
    queued: { color: 'default', label: 'admin.msg.status.queued' },
    sending: { color: 'processing', label: 'admin.msg.status.sending' },
    sent: { color: 'success', label: 'admin.msg.status.sent' },
    failed: { color: 'error', label: 'admin.msg.status.failed' },
  };
  const found = map[status];
  return <StatusTag color={found?.color}>{found ? t(found.label) : status}</StatusTag>;
}

// Webhook delivery ki sthiti — asafal laal, pahunchi hari, kataar
// bhari hone par giri hui narangi, baaki intezaar wali sunahri.
// Na jaana shabd jaisa hai waisa.
function deliveryStatusTag(status: string, t: Translate) {
  const st = status.toLowerCase();
  if (st === 'dropped')
    return <StatusTag color="volcano">{t('admin.whDel.status.dropped')}</StatusTag>;
  if (st === 'failed' || st === 'error' || st === 'dead')
    return <StatusTag color="error">{t('admin.whDel.status.failed')}</StatusTag>;
  if (st === 'delivered' || st === 'success' || st === 'sent' || st === 'ok')
    return <StatusTag color="success">{t('admin.whDel.status.delivered')}</StatusTag>;
  if (st === 'pending' || st === 'queued' || st === 'retrying' || st === 'sending')
    return <StatusTag color="gold">{t('admin.whDel.status.pending')}</StatusTag>;
  return <StatusTag>{status}</StatusTag>;
}

function emptyBlock(title: string, text: string) {
  return (
    <div className="wx-empty">
      <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={null} />
      <div className="wx-empty-title">{title}</div>
      <p className="wx-empty-text">{text}</p>
    </div>
  );
}

export default function AdminPage({
  apiKey,
  section,
  onViewAs,
}: {
  apiKey: string;
  // Chuna hissa App se aata hai — phone par upar nav ke maujooda
  // ⋮ dropdown se, desktop par sidebar se badalta hai.
  section: string;
  onViewAs?: (result: ViewAsResult) => void;
}) {
  const { t, lang, formatDate, formatDateTime } = useI18n();
  const { message, modal } = App.useApp();
  const isPhone = useIsPhone();

  const activeTab = section;
  const [overview, setOverview] = useState<AdminOverview | null>(null);
  // customers = customer hisse me dikhne wali (chhanti ho sakti hai);
  // customersAll = bina chhantni wali poori suchi, sandesh hisse ke
  // customer dropdown ke liye — chhantni use chhota na kare.
  const [customers, setCustomers] = useState<Customer[]>([]);
  const [customersAll, setCustomersAll] = useState<Customer[]>([]);
  const [plans, setPlans] = useState<Plan[]>([]);
  const [custSearch, setCustSearch] = useState('');
  const [custQ, setCustQ] = useState('');
  const [custStatus, setCustStatus] = useState<string | undefined>(undefined);
  const [custPlan, setCustPlan] = useState<string | undefined>(undefined);
  const [custExpiry, setCustExpiry] = useState<string | undefined>(undefined);
  const [custLoading, setCustLoading] = useState(false);
  const [custError, setCustError] = useState('');
  const [exportBusy, setExportBusy] = useState(false);
  const custReqSeq = useRef(0);
  const [instances, setInstances] = useState<AdminInstance[]>([]);
  // Bina chhantni wali poori suchi — sandesh chhantni ke dropdown ke liye.
  const [instancesAll, setInstancesAll] = useState<AdminInstance[]>([]);
  const [instanceFilter, setInstanceFilter] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [busyCustomer, setBusyCustomer] = useState('');
  const [busyInstance, setBusyInstance] = useState('');

  // Naya customer modal
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createPlan, setCreatePlan] = useState('starter');
  const [createEnds, setCreateEnds] = useState<Dayjs | null>(null);
  const [creating, setCreating] = useState(false);
  const [newKey, setNewKey] = useState('');
  const [keyCopied, setKeyCopied] = useState(false);

  // Plan badalna modal
  const [editTarget, setEditTarget] = useState<Customer | null>(null);
  const [editName, setEditName] = useState('');
  const [editEmail, setEditEmail] = useState('');
  const [editPlan, setEditPlan] = useState('starter');
  const [editStatus, setEditStatus] = useState<string>('active');
  const [editEnds, setEditEnds] = useState<Dayjs | null>(null);
  const [saving, setSaving] = useState(false);

  // Customer hatana / password / rate limit modal
  const [deleteTarget, setDeleteTarget] = useState<Customer | null>(null);
  const [deleteName, setDeleteName] = useState('');
  const [deleting, setDeleting] = useState(false);
  const [resetTarget, setResetTarget] = useState<Customer | null>(null);
  const [resetMode, setResetMode] = useState<'generate' | 'own'>('generate');
  const [resetOwn, setResetOwn] = useState('');
  const [resetting, setResetting] = useState(false);
  const [tempPassword, setTempPassword] = useState('');
  const [tempCopied, setTempCopied] = useState(false);
  const [rateTarget, setRateTarget] = useState<Customer | null>(null);
  const [rateRequests, setRateRequests] = useState<number | null>(null);
  const [rateMessages, setRateMessages] = useState<number | null>(null);
  const [rateSaving, setRateSaving] = useState(false);
  // Customer ki API keys / session — ek hi modal, do roop.
  const [accessTarget, setAccessTarget] = useState<{
    customer: Customer;
    kind: 'keys' | 'sessions';
  } | null>(null);
  const [accessKeys, setAccessKeys] = useState<AdminCustomerApiKey[]>([]);
  const [accessSessions, setAccessSessions] = useState<AdminCustomerSession[]>([]);
  const [accessLoading, setAccessLoading] = useState(false);
  const [accessError, setAccessError] = useState('');
  const [accessBusy, setAccessBusy] = useState('');
  const [limitTarget, setLimitTarget] = useState<Customer | null>(null);
  const [limitValue, setLimitValue] = useState<number | null>(null);
  const [limitSaving, setLimitSaving] = useState(false);

  // Sandesh hissa
  const [msgSearch, setMsgSearch] = useState('');
  const [msgQ, setMsgQ] = useState('');
  const [msgCustomer, setMsgCustomer] = useState<string | undefined>(undefined);
  const [msgInstance, setMsgInstance] = useState<string | undefined>(undefined);
  const [msgStatus, setMsgStatus] = useState<string | undefined>(undefined);
  const [msgPage, setMsgPage] = useState(1);
  const [messages, setMessages] = useState<AdminMessage[]>([]);
  const [msgTotal, setMsgTotal] = useState(0);
  const [msgLoading, setMsgLoading] = useState(false);
  const [msgError, setMsgError] = useState('');

  // Kataar + webhook delivery
  const [queue, setQueue] = useState<QueueState | null>(null);
  const [queueLoading, setQueueLoading] = useState(false);
  const [queueBusy, setQueueBusy] = useState(false);
  const [queueError, setQueueError] = useState('');
  const [delStatus, setDelStatus] = useState<string | undefined>(undefined);
  const [delPage, setDelPage] = useState(1);
  const [deliveries, setDeliveries] = useState<WebhookDelivery[]>([]);
  const [delTotal, setDelTotal] = useState(0);
  const [delLoading, setDelLoading] = useState(false);
  const [delError, setDelError] = useState('');

  // System hissa
  const systemLoaded = useRef(false);
  const [annTitle, setAnnTitle] = useState('');
  const [annBody, setAnnBody] = useState('');
  const [annActive, setAnnActive] = useState(false);
  const [annUpdated, setAnnUpdated] = useState<string | null>(null);
  const [annExists, setAnnExists] = useState(false);
  const [annError, setAnnError] = useState('');
  const [annSaving, setAnnSaving] = useState(false);
  const [sendInterval, setSendInterval] = useState<number | null>(null);
  const [signupEnabled, setSignupEnabled] = useState(true);
  const [maintenanceMode, setMaintenanceMode] = useState(false);
  const [settingsError, setSettingsError] = useState('');
  const [settingsSaving, setSettingsSaving] = useState(false);
  const [prices, setPrices] = useState<PlanPrices>({
    starter: { amount: null, currency: '' },
    growth: { amount: null, currency: '' },
    business: { amount: null, currency: '' },
  });
  const [pricesError, setPricesError] = useState('');
  const [pricesSaving, setPricesSaving] = useState(false);
  const [auditPage, setAuditPage] = useState(1);
  const [audit, setAudit] = useState<AuditEntry[]>([]);
  const [auditTotal, setAuditTotal] = useState(0);
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditError, setAuditError] = useState('');
  // Audit chhantni: likha hua (draft) aur lagu (applied) alag hain —
  // Apply dabane par hi server se nayi suchi aati hai.
  const [auditSearchInput, setAuditSearchInput] = useState('');
  const [auditActorInput, setAuditActorInput] = useState('');
  const [auditActionInput, setAuditActionInput] = useState('');
  const [auditQ, setAuditQ] = useState('');
  const [auditActor, setAuditActor] = useState('');
  const [auditAction, setAuditAction] = useState('');
  const auditReqSeq = useRef(0);
  const [backupBusy, setBackupBusy] = useState(false);

  const errText = useCallback(
    (e: unknown, fallback: MessageKey) => {
      // Machine code mile to sandesh apni bhasha me (jaise
      // email_taken); warna server ka sandesh jaisa hai waisa.
      const codeKey = serverCodeKey((e as ApiError)?.code);
      if (codeKey) return t(codeKey);
      return e instanceof Error && e.message ? e.message : t(fallback);
    },
    [t],
  );

  const loadInstances = useCallback(
    async (state: string) => {
      const inst = await adminApi.listInstances(apiKey, state || undefined);
      setInstances(inst);
      if (!state) setInstancesAll(inst);
    },
    [apiKey],
  );

  const custFiltersActive = !!(custQ || custStatus || custPlan || custExpiry);

  // Sirf customer suchi chhantni ke saath dobara lao — baaki page
  // (overview ke ankde, dropdown) isse nahi badalta. Tezi se
  // chhantni badle to purana jawab naye ko na dabaye, isliye kram
  // number ki jaanch hai. List khaali nahi hoti, upar loading ghumta hai.
  const loadCustomers = useCallback(
    async (filters: CustomerFilters) => {
      if (!apiKey) return;
      const seq = ++custReqSeq.current;
      setCustLoading(true);
      try {
        const res = await adminApi.listCustomers(apiKey, filters);
        if (seq !== custReqSeq.current) return;
        setCustomers(res.customers);
        setPlans(res.plans);
        if (!filters.q && !filters.status && !filters.plan && !filters.expiry) {
          setCustomersAll(res.customers);
        }
        setCustError('');
      } catch (e) {
        if (seq === custReqSeq.current) setCustError(errText(e, 'admin.loadFailed'));
      } finally {
        if (seq === custReqSeq.current) setCustLoading(false);
      }
    },
    [apiKey, errText],
  );

  const applyCustFilters = (next: {
    q: string;
    status?: string;
    plan?: string;
    expiry?: string;
  }) => {
    setCustQ(next.q);
    setCustStatus(next.status);
    setCustPlan(next.plan);
    setCustExpiry(next.expiry);
    void loadCustomers({
      q: next.q || undefined,
      status: next.status as CustomerFilters['status'],
      plan: next.plan,
      expiry: next.expiry as CustomerFilters['expiry'],
    });
  };

  const clearCustFilters = () => {
    setCustSearch('');
    applyCustFilters({ q: '' });
  };

  // Chhanti hui suchi CSV me — backup ki tarah blob lekar download.
  const exportCustomersCsv = async () => {
    setExportBusy(true);
    try {
      const blob = await adminApi.exportCustomersCsv(apiKey, {
        q: custQ || undefined,
        status: custStatus as CustomerFilters['status'],
        plan: custPlan,
        expiry: custExpiry as CustomerFilters['expiry'],
      });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = 'wapix-customers.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 4000);
      message.success(t('admin.cust.exportDone'));
    } catch (e) {
      message.error(errText(e, 'admin.cust.exportFailed'));
    } finally {
      setExportBusy(false);
    }
  };

  const refresh = useCallback(async () => {
    if (!apiKey) return;
    setLoading(true);
    try {
      // Overview ke ankde aur dropdown wali suchi hamesha bina
      // chhantni ke; customer hisse ki suchi lagi chhantni ke saath,
      // taaki koi kaam (suspend/edit) ke baad chhantni na ude.
      const filters: CustomerFilters = {
        q: custQ || undefined,
        status: custStatus as CustomerFilters['status'],
        plan: custPlan,
        expiry: custExpiry as CustomerFilters['expiry'],
      };
      const filtered = !!(filters.q || filters.status || filters.plan || filters.expiry);
      const [ov, custAll, custFiltered] = await Promise.all([
        adminApi.overview(apiKey),
        adminApi.listCustomers(apiKey),
        filtered ? adminApi.listCustomers(apiKey, filters) : Promise.resolve(null),
        loadInstances(instanceFilter),
      ]);
      setOverview(ov);
      setCustomersAll(custAll.customers);
      setCustomers(custFiltered ? custFiltered.customers : custAll.customers);
      setPlans(custAll.plans);
      setError('');
      setCustError('');
    } catch (e) {
      setError(errText(e, 'admin.loadFailed'));
    } finally {
      setLoading(false);
    }
  }, [apiKey, instanceFilter, loadInstances, errText, custQ, custStatus, custPlan, custExpiry]);

  useEffect(() => {
    void refresh();
    // Sirf pehli baar; chhantni badalne par alag se load hota hai.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [apiKey]);

  const changeInstanceFilter = async (state: string) => {
    setInstanceFilter(state);
    setLoading(true);
    try {
      await loadInstances(state);
      setError('');
    } catch (e) {
      setError(errText(e, 'admin.loadFailed'));
    } finally {
      setLoading(false);
    }
  };

  // ---- Customer kaam ----

  const createCustomer = async () => {
    setCreating(true);
    try {
      const created = await adminApi.createCustomer(apiKey, {
        name: createName.trim(),
        plan: createPlan,
        subscription_ends_at: createEnds ? createEnds.toISOString() : undefined,
      });
      setNewKey(created.api_key ?? '');
      setKeyCopied(false);
      message.success(t('admin.customerCreated'));
      await refresh();
    } catch (e) {
      message.error(errText(e, 'admin.customerCreateFailed'));
    } finally {
      setCreating(false);
    }
  };

  const openEdit = (c: Customer) => {
    setEditTarget(c);
    setEditName(c.name);
    setEditEmail(c.email);
    setEditPlan(c.plan);
    setEditStatus(c.subscription_status === 'grace' ? 'active' : c.subscription_status);
    setEditEnds(null);
  };

  const saveEdit = async () => {
    if (!editTarget) return;
    if (!editName.trim()) {
      message.warning(t('profile.nameRequired'));
      return;
    }
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(editEmail.trim())) {
      message.warning(t('login.emailInvalid'));
      return;
    }
    setSaving(true);
    try {
      await adminApi.updateCustomer(apiKey, editTarget.id, {
        // Naam/email sirf badle hon tab bhejo — email takraav par
        // server 409 code email_taken deta hai, errText use
        // apni bhasha me dikhata hai.
        name: editName.trim() !== editTarget.name ? editName.trim() : undefined,
        email: editEmail.trim() !== editTarget.email ? editEmail.trim() : undefined,
        plan: editPlan,
        subscription_status: editStatus,
        // Taarikh chuni ho to wahi; na chuni ho to purani waisi rahegi.
        subscription_ends_at: editEnds ? editEnds.toISOString() : undefined,
      });
      message.success(t('admin.planSaved'));
      setEditTarget(null);
      await refresh();
    } catch (e) {
      message.error(errText(e, 'admin.planSaveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const suspendCustomer = (c: Customer) => {
    modal.confirm({
      title: t('admin.suspend.confirmTitle', { name: c.name }),
      content: t('admin.suspend.confirmText'),
      okText: t('admin.suspend.ok'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: async () => {
        setBusyCustomer(c.id);
        try {
          await adminApi.suspendCustomer(apiKey, c.id);
          message.success(t('admin.suspend.done'));
          await refresh();
        } catch (e) {
          message.error(errText(e, 'admin.suspend.failed'));
        } finally {
          setBusyCustomer('');
        }
      },
    });
  };

  const activateCustomer = async (c: Customer) => {
    setBusyCustomer(c.id);
    try {
      await adminApi.activateCustomer(apiKey, c.id);
      message.success(t('admin.activate.done'));
      await refresh();
    } catch (e) {
      message.error(errText(e, 'admin.activate.failed'));
    } finally {
      setBusyCustomer('');
    }
  };

  const deleteCustomer = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await adminApi.deleteCustomer(apiKey, deleteTarget.id);
      message.success(t('admin.deleteCustomer.done'));
      setDeleteTarget(null);
      setDeleteName('');
      await refresh();
    } catch (e) {
      message.error(errText(e, 'admin.deleteCustomer.failed'));
    } finally {
      setDeleting(false);
    }
  };

  const openReset = (c: Customer) => {
    setResetTarget(c);
    setResetMode('generate');
    setResetOwn('');
    setTempPassword('');
    setTempCopied(false);
  };

  const resetPassword = async () => {
    if (!resetTarget) return;
    if (resetMode === 'own' && resetOwn.length < 8) {
      message.warning(t('admin.resetPw.ownMin'));
      return;
    }
    setResetting(true);
    try {
      const res = await adminApi.resetCustomerPassword(
        apiKey,
        resetTarget.id,
        resetMode === 'own' ? resetOwn : undefined,
      );
      if (res.temporary_password) {
        setTempPassword(res.temporary_password);
        setTempCopied(false);
      } else {
        message.success(t('admin.resetPw.doneOwn'));
        setResetTarget(null);
      }
    } catch (e) {
      message.error(errText(e, 'admin.resetPw.failed'));
    } finally {
      setResetting(false);
    }
  };

  const copyText = async (text: string, onDone: () => void) => {
    try {
      await navigator.clipboard.writeText(text);
      onDone();
      message.success(t('keys.copied'));
    } catch {
      message.warning(t('keys.copyFailed'));
    }
  };

  const closeResetModal = () => {
    if (!tempPassword || tempCopied) {
      setResetTarget(null);
      return;
    }
    modal.confirm({
      title: t('keys.closeWithoutCopyTitle'),
      content: t('keys.closeWithoutCopyText'),
      okText: t('keys.closeAnyway'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => setResetTarget(null),
    });
  };

  const viewAsCustomer = (c: Customer) => {
    modal.confirm({
      title: t('admin.viewAs.confirmTitle', { name: c.name }),
      content: t('admin.viewAs.confirmText'),
      okText: t('admin.viewAs.ok'),
      cancelText: t('common.cancel'),
      onOk: async () => {
        setBusyCustomer(c.id);
        try {
          const result = await adminApi.viewAsCustomer(apiKey, c.id);
          if (!onViewAs || !result.token) throw new Error(t('admin.viewAs.failed'));
          onViewAs(result);
        } catch (e) {
          message.error(errText(e, 'admin.viewAs.failed'));
        } finally {
          setBusyCustomer('');
        }
      },
    });
  };

  const openRateLimit = (c: Customer) => {
    setRateTarget(c);
    setRateRequests(c.requests_per_minute ? c.requests_per_minute : null);
    setRateMessages(c.messages_per_minute ? c.messages_per_minute : null);
  };

  const saveRateLimit = async () => {
    if (!rateTarget) return;
    setRateSaving(true);
    try {
      await adminApi.setCustomerRateLimit(apiKey, rateTarget.id, {
        requests_per_minute: rateRequests ?? 0,
        messages_per_minute: rateMessages ?? 0,
      });
      message.success(t('admin.rateLimit.done'));
      setRateTarget(null);
      await refresh();
    } catch (e) {
      message.error(errText(e, 'admin.rateLimit.failed'));
    } finally {
      setRateSaving(false);
    }
  };

  const openInstanceLimit = (c: Customer) => {
    setLimitTarget(c);
    setLimitValue(c.custom_instance_limit ? c.custom_instance_limit : null);
  };

  const saveInstanceLimit = async () => {
    if (!limitTarget) return;
    setLimitSaving(true);
    try {
      await adminApi.setCustomerInstanceLimit(apiKey, limitTarget.id, {
        custom_instance_limit: limitValue ?? 0,
      });
      message.success(t('admin.instanceLimit.done'));
      setLimitTarget(null);
      await refresh();
    } catch (e) {
      message.error(errText(e, 'admin.instanceLimit.failed'));
    } finally {
      setLimitSaving(false);
    }
  };

  const instanceLimitLine = (c: Customer) =>
    c.custom_instance_limit ? (
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t('admin.instanceLimit.line', {
          limit: c.custom_instance_limit,
          planLimit: c.plan_instance_limit ?? c.instance_limit,
        })}
      </Typography.Text>
    ) : null;

  const rateLimitLine = (c: Customer) => (
    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
      {t('admin.rateLimit.line', {
        requests: c.requests_per_minute ? c.requests_per_minute : t('admin.rateLimit.defaultWord'),
        messages: c.messages_per_minute ? c.messages_per_minute : t('admin.rateLimit.defaultWord'),
      })}
    </Typography.Text>
  );

  // ---- Customer API keys / session ----

  const loadAccess = useCallback(
    async (customer: Customer, kind: 'keys' | 'sessions') => {
      setAccessLoading(true);
      setAccessError('');
      try {
        if (kind === 'keys') {
          setAccessKeys(await adminApi.listCustomerApiKeys(apiKey, customer.id));
        } else {
          setAccessSessions(await adminApi.listCustomerSessions(apiKey, customer.id));
        }
      } catch (e) {
        setAccessError(
          errText(e, kind === 'keys' ? 'admin.keys.loadFailed' : 'admin.sessions.loadFailed'),
        );
      } finally {
        setAccessLoading(false);
      }
    },
    [apiKey, errText],
  );

  const openAccess = (c: Customer, kind: 'keys' | 'sessions') => {
    setAccessTarget({ customer: c, kind });
    setAccessKeys([]);
    setAccessSessions([]);
    void loadAccess(c, kind);
  };

  const revokeAccessOne = (id: string) => {
    if (!accessTarget) return;
    const { customer, kind } = accessTarget;
    modal.confirm({
      title: t(kind === 'keys' ? 'admin.keys.revokeConfirmTitle' : 'admin.sessions.closeConfirmTitle'),
      content: t(kind === 'keys' ? 'admin.keys.revokeConfirmText' : 'admin.sessions.closeConfirmText'),
      okText: t(kind === 'keys' ? 'keys.revokeBtn' : 'admin.sessions.close'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: async () => {
        setAccessBusy(id);
        try {
          if (kind === 'keys') await adminApi.revokeCustomerApiKey(apiKey, customer.id, id);
          else await adminApi.revokeCustomerSession(apiKey, customer.id, id);
          message.success(t(kind === 'keys' ? 'admin.keys.revokeDone' : 'admin.sessions.closeDone'));
          await loadAccess(customer, kind);
        } catch (e) {
          message.error(errText(e, kind === 'keys' ? 'admin.keys.revokeFailed' : 'admin.sessions.closeFailed'));
        } finally {
          setAccessBusy('');
        }
      },
    });
  };

  const revokeAccessAll = () => {
    if (!accessTarget) return;
    const { customer, kind } = accessTarget;
    modal.confirm({
      title: t(kind === 'keys' ? 'admin.keys.revokeAllConfirmTitle' : 'admin.sessions.closeAllConfirmTitle'),
      content: t(kind === 'keys' ? 'admin.keys.revokeAllConfirmText' : 'admin.sessions.closeAllConfirmText'),
      okText: t(kind === 'keys' ? 'admin.keys.revokeAll' : 'admin.sessions.closeAll'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: async () => {
        setAccessBusy('all');
        try {
          const res =
            kind === 'keys'
              ? await adminApi.revokeAllCustomerApiKeys(apiKey, customer.id)
              : await adminApi.revokeAllCustomerSessions(apiKey, customer.id);
          message.success(
            t(kind === 'keys' ? 'admin.keys.revokeAllDone' : 'admin.sessions.closeAllDone', {
              count: res.revoked ?? 0,
            }),
          );
          await loadAccess(customer, kind);
        } catch (e) {
          message.error(errText(e, kind === 'keys' ? 'admin.keys.revokeAllFailed' : 'admin.sessions.closeAllFailed'));
        } finally {
          setAccessBusy('');
        }
      },
    });
  };

  const customerMenu = (c: Customer): MenuProps => ({
    items: [
      { key: 'change-plan', icon: <CrownOutlined />, label: t('admin.changePlan') },
      c.subscription_status === 'suspended'
        ? { key: 'activate', icon: <PlayCircleOutlined />, label: t('admin.action.activate') }
        : { key: 'suspend', icon: <PauseCircleOutlined />, label: t('admin.action.suspend'), danger: true },
      { key: 'view-as', icon: <EyeOutlined />, label: t('admin.action.viewAs') },
      { key: 'reset-password', icon: <KeyOutlined />, label: t('admin.action.resetPassword'), danger: true },
      { key: 'rate-limit', icon: <ThunderboltOutlined />, label: t('admin.action.rateLimit') },
      { key: 'instance-limit', icon: <MobileOutlined />, label: t('admin.action.instanceLimit') },
      { key: 'api-keys', icon: <KeyOutlined />, label: t('admin.action.apiKeys') },
      { key: 'sessions', icon: <DesktopOutlined />, label: t('admin.action.sessions') },
      { type: 'divider' },
      { key: 'delete', icon: <DeleteOutlined />, label: t('admin.action.deleteCustomer'), danger: true },
    ],
    onClick: ({ key }) => {
      if (key === 'change-plan') openEdit(c);
      else if (key === 'suspend') suspendCustomer(c);
      else if (key === 'activate') void activateCustomer(c);
      else if (key === 'view-as') viewAsCustomer(c);
      else if (key === 'reset-password') openReset(c);
      else if (key === 'rate-limit') openRateLimit(c);
      else if (key === 'instance-limit') openInstanceLimit(c);
      else if (key === 'api-keys') openAccess(c, 'keys');
      else if (key === 'sessions') openAccess(c, 'sessions');
      else if (key === 'delete') {
        setDeleteTarget(c);
        setDeleteName('');
      }
    },
  });

  const customerActions = (c: Customer) => (
    <Space size={6} wrap>
      <Button size="small" type="primary" onClick={() => openEdit(c)}>
        {t('admin.changePlan')}
      </Button>
      <Dropdown menu={customerMenu(c)} trigger={['click']}>
        <Button
          size="small"
          icon={<EllipsisOutlined />}
          loading={busyCustomer === c.id}
          aria-label={t('common.moreActions')}
        />
      </Dropdown>
    </Space>
  );

  // ---- Instance kaam ----

  const instanceAction = (
    inst: AdminInstance,
    action: 'disconnect' | 'logout' | 'restart' | 'delete',
  ) => {
    const name = inst.name || 'Instance';
    const conf = {
      disconnect: {
        title: t('admin.inst.disconnectConfirmTitle', { name }),
        text: t('admin.inst.disconnectConfirmText'),
        ok: t('admin.inst.disconnectOk'),
        done: t('admin.inst.disconnectedDone'),
        run: () => adminApi.disconnectInstance(apiKey, inst.id),
        danger: true,
      },
      logout: {
        title: t('admin.inst.logoutConfirmTitle', { name }),
        text: t('admin.inst.logoutConfirmText'),
        ok: t('admin.inst.logoutOk'),
        done: t('admin.inst.loggedOutDone'),
        run: () => adminApi.logoutInstance(apiKey, inst.id),
        danger: true,
      },
      restart: {
        title: t('admin.inst.restartConfirmTitle', { name }),
        text: t('admin.inst.restartConfirmText'),
        ok: t('admin.inst.restartOk'),
        done: t('admin.inst.restartedDone'),
        run: () => adminApi.restartInstance(apiKey, inst.id),
        danger: false,
      },
      delete: {
        title: t('admin.inst.deleteConfirmTitle', { name }),
        text: t('admin.inst.deleteConfirmText'),
        ok: t('admin.inst.deleteOk'),
        done: t('admin.inst.deletedDone'),
        run: () => adminApi.deleteInstance(apiKey, inst.id),
        danger: true,
      },
    }[action];
    modal.confirm({
      title: conf.title,
      content: conf.text,
      okText: conf.ok,
      okButtonProps: { danger: conf.danger },
      cancelText: t('common.cancel'),
      onOk: async () => {
        setBusyInstance(inst.id);
        try {
          await conf.run();
          message.success(conf.done);
          await refresh();
        } catch (e) {
          message.error(errText(e, 'admin.inst.actionFailed'));
        } finally {
          setBusyInstance('');
        }
      },
    });
  };

  const instanceMenu = (inst: AdminInstance): MenuProps => ({
    items: [
      {
        key: 'disconnect',
        icon: <DisconnectOutlined />,
        label: t('admin.inst.disconnect'),
        disabled: !['connected', 'link-pending', 'restricted'].includes(inst.state),
      },
      {
        key: 'restart',
        icon: <ReloadOutlined />,
        label: t('admin.inst.restart'),
        disabled: ['logged-out', 'closed', 'created'].includes(inst.state),
      },
      {
        key: 'logout',
        danger: true,
        icon: <LogoutOutlined />,
        label: t('admin.inst.logout'),
        disabled: ['logged-out', 'closed'].includes(inst.state),
      },
      { type: 'divider' },
      { key: 'delete', icon: <DeleteOutlined />, label: t('admin.inst.delete'), danger: true },
    ],
    onClick: ({ key }) =>
      instanceAction(inst, key as 'disconnect' | 'logout' | 'restart' | 'delete'),
  });

  const instanceActions = (inst: AdminInstance) => (
    <Dropdown menu={instanceMenu(inst)} trigger={['click']}>
      <Button
        size="small"
        icon={<EllipsisOutlined />}
        loading={busyInstance === inst.id}
        aria-label={t('common.moreActions')}
      />
    </Dropdown>
  );

  // ---- Sandesh / kataar / delivery load ----

  const loadMessages = useCallback(async () => {
    if (!apiKey) return;
    setMsgLoading(true);
    try {
      const res = await adminApi.listMessages(apiKey, {
        customer_id: msgCustomer,
        instance_id: msgInstance,
        status: msgStatus,
        q: msgQ || undefined,
        limit: PAGE_SIZE,
        offset: (msgPage - 1) * PAGE_SIZE,
      });
      setMessages(res.messages ?? []);
      setMsgTotal(res.total ?? 0);
      setMsgError('');
    } catch (e) {
      setMsgError(errText(e, 'admin.msg.loadFailed'));
    } finally {
      setMsgLoading(false);
    }
  }, [apiKey, msgCustomer, msgInstance, msgStatus, msgQ, msgPage, errText]);

  useEffect(() => {
    if (activeTab === 'messages') void loadMessages();
  }, [activeTab, loadMessages]);

  const loadQueue = useCallback(async () => {
    if (!apiKey) return;
    setQueueLoading(true);
    try {
      setQueue(await adminApi.getQueue(apiKey));
      setQueueError('');
    } catch (e) {
      setQueueError(errText(e, 'admin.queue.loadFailed'));
    } finally {
      setQueueLoading(false);
    }
  }, [apiKey, errText]);

  const loadDeliveries = useCallback(async () => {
    if (!apiKey) return;
    setDelLoading(true);
    try {
      const res = await adminApi.listWebhookDeliveries(apiKey, {
        status: delStatus,
        limit: PAGE_SIZE,
        offset: (delPage - 1) * PAGE_SIZE,
      });
      setDeliveries(res.deliveries ?? []);
      setDelTotal(res.total ?? 0);
      setDelError('');
    } catch (e) {
      setDelError(errText(e, 'admin.whDel.loadFailed'));
    } finally {
      setDelLoading(false);
    }
  }, [apiKey, delStatus, delPage, errText]);

  useEffect(() => {
    if (activeTab !== 'queue') return;
    void loadQueue();
    void loadDeliveries();
    // Kataar ke ankde taaza rahein jab ye hissa khula ho.
    const id = window.setInterval(() => void loadQueue(), 15000);
    return () => window.clearInterval(id);
  }, [activeTab, loadQueue, loadDeliveries]);

  const setQueuePaused = async (paused: boolean) => {
    setQueueBusy(true);
    try {
      setQueue(await adminApi.setQueuePaused(apiKey, paused));
      message.success(t(paused ? 'admin.queue.pausedDone' : 'admin.queue.resumedDone'));
    } catch (e) {
      message.error(errText(e, 'admin.queue.failed'));
    } finally {
      setQueueBusy(false);
    }
  };

  const pauseQueue = () => {
    modal.confirm({
      title: t('admin.queue.pauseConfirmTitle'),
      content: t('admin.queue.pauseConfirmText'),
      okText: t('admin.queue.pauseOk'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => setQueuePaused(true),
    });
  };

  // ---- System load / save ----

  const auditFiltersActive = !!(auditQ || auditActor || auditAction);

  const loadAudit = useCallback(async () => {
    if (!apiKey) return;
    const seq = ++auditReqSeq.current;
    setAuditLoading(true);
    try {
      const res = await adminApi.listAuditLog(apiKey, {
        q: auditQ || undefined,
        action: auditAction || undefined,
        actor: auditActor || undefined,
        limit: PAGE_SIZE,
        offset: (auditPage - 1) * PAGE_SIZE,
      });
      if (seq !== auditReqSeq.current) return;
      setAudit(res.entries ?? []);
      setAuditTotal(res.total ?? 0);
      setAuditError('');
    } catch (e) {
      if (seq === auditReqSeq.current) {
        setAuditError(errText(e, 'admin.system.audit.loadFailed'));
      }
    } finally {
      if (seq === auditReqSeq.current) setAuditLoading(false);
    }
  }, [apiKey, auditPage, auditQ, auditActor, auditAction, errText]);

  // Apply/Clear par hamesha pehle page se — chhanti suchi me purana
  // page number khaali pad sakta hai.
  const applyAuditFilters = () => {
    const next = {
      q: auditSearchInput.trim(),
      actor: auditActorInput.trim(),
      action: auditActionInput.trim(),
    };
    if (next.q === auditQ && next.actor === auditActor && next.action === auditAction) {
      if (auditPage === 1) void loadAudit();
      else setAuditPage(1);
      return;
    }
    setAuditQ(next.q);
    setAuditActor(next.actor);
    setAuditAction(next.action);
    setAuditPage(1);
  };

  const clearAuditFilters = () => {
    setAuditSearchInput('');
    setAuditActorInput('');
    setAuditActionInput('');
    if (!auditFiltersActive) {
      if (auditPage !== 1) setAuditPage(1);
      return;
    }
    setAuditQ('');
    setAuditActor('');
    setAuditAction('');
    setAuditPage(1);
  };

  const loadSystem = useCallback(async () => {
    if (!apiKey) return;
    systemLoaded.current = true;
    const [ann, settings, planPrices] = await Promise.allSettled([
      adminApi.getAnnouncement(apiKey),
      adminApi.getSettings(apiKey),
      adminApi.getPlanPrices(apiKey),
    ]);
    if (ann.status === 'fulfilled') {
      setAnnTitle(ann.value.title ?? '');
      setAnnBody(ann.value.body ?? '');
      setAnnActive(!!ann.value.active);
      setAnnUpdated(ann.value.updated_at ?? null);
      setAnnExists(!!(ann.value.title || ann.value.body || ann.value.updated_at));
      setAnnError('');
    } else if ((ann.reason as { status?: number })?.status === 404) {
      // 404 matlab ghoshna abhi set hi nahi hai — khaali form sahi hai.
      setAnnTitle('');
      setAnnBody('');
      setAnnActive(false);
      setAnnUpdated(null);
      setAnnExists(false);
      setAnnError('');
    } else {
      setAnnError(errText(ann.reason, 'admin.system.announcement.loadFailed'));
    }
    if (settings.status === 'fulfilled') {
      setSendInterval(
        typeof settings.value.send_interval_ms === 'number'
          ? settings.value.send_interval_ms
          : null,
      );
      setSignupEnabled(settings.value.signup_enabled !== false);
      setMaintenanceMode(settings.value.maintenance_mode === true);
      setSettingsError('');
    } else {
      setSettingsError(errText(settings.reason, 'admin.system.settings.loadFailed'));
    }
    if (planPrices.status === 'fulfilled') {
      const next = {} as PlanPrices;
      for (const id of PLAN_IDS) {
        const p = planPrices.value[id];
        next[id] = {
          amount: p && typeof p.amount === 'number' ? p.amount : null,
          currency: p?.currency ?? '',
        };
      }
      setPrices(next);
      setPricesError('');
    } else {
      setPricesError(errText(planPrices.reason, 'admin.system.prices.loadFailed'));
    }
    void loadAudit();
  }, [apiKey, errText, loadAudit]);

  useEffect(() => {
    if (activeTab === 'system' && !systemLoaded.current) void loadSystem();
  }, [activeTab, loadSystem]);

  useEffect(() => {
    if (activeTab === 'system' && systemLoaded.current) void loadAudit();
    // Page ya lagi chhantni badalne par; pehla load loadSystem karta hai.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [auditPage, auditQ, auditActor, auditAction]);

  const saveAnnouncement = async () => {
    setAnnSaving(true);
    try {
      const saved = await adminApi.saveAnnouncement(apiKey, {
        title: annTitle.trim(),
        body: annBody.trim(),
        active: annActive,
      });
      setAnnUpdated(saved.updated_at ?? null);
      setAnnExists(true);
      message.success(t('admin.system.announcement.saved'));
    } catch (e) {
      message.error(errText(e, 'admin.system.announcement.saveFailed'));
    } finally {
      setAnnSaving(false);
    }
  };

  const removeAnnouncement = () => {
    modal.confirm({
      title: t('admin.system.announcement.removeConfirmTitle'),
      content: t('admin.system.announcement.removeConfirmText'),
      okText: t('admin.system.announcement.removeOk'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: async () => {
        setAnnSaving(true);
        try {
          await adminApi.deleteAnnouncement(apiKey);
          setAnnTitle('');
          setAnnBody('');
          setAnnActive(false);
          setAnnUpdated(null);
          setAnnExists(false);
          message.success(t('admin.system.announcement.removed'));
        } catch (e) {
          message.error(errText(e, 'admin.system.announcement.removeFailed'));
        } finally {
          setAnnSaving(false);
        }
      },
    });
  };

  // Maintenance chalu karna bada kadam hai — pehle chetaavni
  // confirm, phir switch chalu hota hai (Save dabane par lagu).
  const onMaintenanceToggle = (checked: boolean) => {
    if (!checked) {
      setMaintenanceMode(false);
      return;
    }
    modal.confirm({
      title: t('admin.system.settings.maintenanceConfirmTitle'),
      content: t('admin.system.settings.maintenanceConfirmText'),
      okText: t('admin.system.settings.maintenanceConfirmOk'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => setMaintenanceMode(true),
    });
  };

  const saveSettings = async () => {
    if (sendInterval === null || !Number.isInteger(sendInterval) || sendInterval < 0) {
      message.warning(t('admin.system.settings.invalid'));
      return;
    }
    setSettingsSaving(true);
    try {
      const saved = await adminApi.saveSettings(apiKey, {
        send_interval_ms: sendInterval,
        signup_enabled: signupEnabled,
        maintenance_mode: maintenanceMode,
      });
      setSendInterval(saved.send_interval_ms);
      if (typeof saved.signup_enabled === 'boolean') setSignupEnabled(saved.signup_enabled);
      if (typeof saved.maintenance_mode === 'boolean') setMaintenanceMode(saved.maintenance_mode);
      message.success(t('admin.system.settings.saved'));
    } catch (e) {
      message.error(errText(e, 'admin.system.settings.saveFailed'));
    } finally {
      setSettingsSaving(false);
    }
  };

  const savePrices = async () => {
    for (const id of PLAN_IDS) {
      if (prices[id].amount !== null && !prices[id].currency.trim()) {
        message.warning(t('admin.system.prices.currencyRequired'));
        return;
      }
    }
    setPricesSaving(true);
    try {
      const body = {} as PlanPrices;
      for (const id of PLAN_IDS) {
        body[id] = {
          amount: prices[id].amount,
          currency: prices[id].currency.trim().toUpperCase(),
        };
      }
      await adminApi.savePlanPrices(apiKey, body);
      setPrices(body);
      message.success(t('admin.system.prices.saved'));
    } catch (e) {
      message.error(errText(e, 'admin.system.prices.saveFailed'));
    } finally {
      setPricesSaving(false);
    }
  };

  const downloadBackup = () => {
    modal.confirm({
      title: t('admin.system.backup.confirmTitle'),
      content: t('admin.system.backup.confirmText'),
      okText: t('admin.system.backup.ok'),
      cancelText: t('common.cancel'),
      onOk: async () => {
        setBackupBusy(true);
        try {
          const { blob, filename } = await adminApi.downloadBackup(apiKey);
          const url = URL.createObjectURL(blob);
          const a = document.createElement('a');
          a.href = url;
          a.download = filename;
          document.body.appendChild(a);
          a.click();
          a.remove();
          window.setTimeout(() => URL.revokeObjectURL(url), 4000);
          message.success(t('admin.system.backup.done'));
        } catch (e) {
          message.error(errText(e, 'admin.system.backup.failed'));
        } finally {
          setBackupBusy(false);
        }
      },
    });
  };

  const copyNewKey = () => void copyText(newKey, () => setKeyCopied(true));

  const closeCreateModal = () => {
    if (!newKey || keyCopied) {
      setCreateOpen(false);
      return;
    }
    Modal.confirm({
      title: t('keys.closeWithoutCopyTitle'),
      content: t('keys.closeWithoutCopyText'),
      okText: t('keys.closeAnyway'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => setCreateOpen(false),
    });
  };

  const planOptions = (plans.length
    ? plans
    : [
        { id: 'starter', name: 'Starter', instance_limit: 1 },
        { id: 'growth', name: 'Growth', instance_limit: 5 },
        { id: 'business', name: 'Business', instance_limit: 20 },
      ]
  ).map((p) => ({
    value: p.id,
    label: t('admin.planOption', { name: p.name, limit: p.instance_limit }),
  }));

  const restrictedCount = overview
    ? (overview.instances_restricted ?? overview.instances_by_state['restricted'] ?? 0)
    : 0;

  const refreshActiveTab = () => {
    if (activeTab === 'messages') void loadMessages();
    else if (activeTab === 'queue') {
      void loadQueue();
      void loadDeliveries();
    } else if (activeTab === 'system') void loadSystem();
    else void refresh();
  };

  // ---- Hisse (tabs ke andar) ----

  const overviewSection = (
    <section>
      <Typography.Title level={4} style={{ marginTop: 0 }}>
        {t('admin.serverHealth')}
      </Typography.Title>
      {loading && !overview ? (
        <Skeleton active paragraph={{ rows: 3 }} />
      ) : (
        <dl
          style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))',
            gap: '14px 24px',
            margin: 0,
          }}
        >
          {(
            [
              [t('admin.stat.customers'), overview?.customers],
              [t('admin.stat.totalInstances'), overview?.instances],
              [
                t('common.connected'),
                overview
                  ? (overview.instances_connected ??
                    overview.instances_by_state['connected'] ??
                    0)
                  : undefined,
              ],
              [t('common.restricted'), overview ? restrictedCount : undefined],
              [
                t('common.loggedOut'),
                overview
                  ? (overview.instances_logged_out ??
                    overview.instances_by_state['logged-out'] ??
                    0)
                  : undefined,
              ],
              [t('admin.stat.disconnects24h'), overview?.disconnects_last_24h],
              [
                t('admin.stat.queueQueuedSending'),
                overview ? `${overview.queue_queued} / ${overview.queue_sending}` : undefined,
              ],
              [
                t('admin.stat.messagesSentFailed'),
                overview ? `${overview.messages_sent} / ${overview.messages_failed}` : undefined,
              ],
            ] as [string, React.ReactNode][]
          ).map(([label, value]) => (
            <div key={label}>
              <dt style={{ color: '#5c6f76', fontSize: 13 }}>{label}</dt>
              <dd style={{ margin: 0, fontSize: 22, fontWeight: 650 }}>{value ?? '—'}</dd>
            </div>
          ))}
        </dl>
      )}
    </section>
  );

  const customerCard = (c: Customer) => {
    const tag = statusTag[c.subscription_status];
    return (
      <div key={c.id} style={{ padding: '12px 0', borderBottom: '1px solid #e3e8ea' }}>
        <Space direction="vertical" size={4} style={{ width: '100%' }}>
          <Space wrap>
            <Typography.Text strong>{c.name}</Typography.Text>
            <Typography.Text type="secondary">{planDisplayName(c.plan, plans)}</Typography.Text>
<StatusTag color={tag.color}>{t(tag.label)}</StatusTag>
          </Space>
          {c.email && <Typography.Text type="secondary">{c.email}</Typography.Text>}
          <Typography.Text type="secondary">
            {t('admin.instancesLine', {
              used: c.instances_used,
              limit: c.instance_limit,
              connected: c.instances_connected,
            })}
          </Typography.Text>
          <Typography.Text type="secondary">
            {t('admin.subEnds', { date: formatDate(c.subscription_ends_at) })}
            {c.subscription_status === 'grace' &&
              ` · ${t('admin.graceEnds', { date: formatDate(c.grace_ends_at) })}`}
          </Typography.Text>
          {instanceLimitLine(c)}
          {rateLimitLine(c)}
          {customerActions(c)}
        </Space>
      </div>
    );
  };

  const customersSection = (
    <Card
      title={t('admin.customersAndPlans')}
      extra={
        <Button
          type="primary"
          disabled={!apiKey}
          onClick={() => {
            setCreateName('');
            setCreatePlan('starter');
            setCreateEnds(null);
            setNewKey('');
            setCreateOpen(true);
          }}
        >
          {t('admin.addCustomer')}
        </Button>
      }
    >
      {/* Khoj/chhantni — sandesh hisse jaisi hi: khoj Enter/button par,
          baaki chunav badalte hi server se chhanti suchi aati hai.
          Phone par ye niyantran lapet kar neeche-neeche aa jate hain. */}
      <Space wrap size={10} style={{ marginBottom: 12 }}>
        <Input.Search
          placeholder={t('admin.cust.searchPlaceholder')}
          value={custSearch}
          onChange={(e) => setCustSearch(e.target.value)}
          onSearch={(v) =>
            applyCustFilters({ q: v.trim(), status: custStatus, plan: custPlan, expiry: custExpiry })
          }
          allowClear
          style={{ width: 240, maxWidth: '100%' }}
        />
        <Select
          aria-label={t('common.status')}
          placeholder={t('admin.msg.allStatuses')}
          value={custStatus}
          allowClear
          onChange={(v) =>
            applyCustFilters({ q: custQ, status: v, plan: custPlan, expiry: custExpiry })
          }
          style={{ minWidth: 170, maxWidth: '100%' }}
          options={(Object.keys(statusTag) as SubscriptionStatus[]).map((s) => ({
            value: s,
            label: t(statusTag[s].label),
          }))}
        />
        <Select
          aria-label={t('common.plan')}
          placeholder={t('admin.cust.allPlans')}
          value={custPlan}
          allowClear
          onChange={(v) =>
            applyCustFilters({ q: custQ, status: custStatus, plan: v, expiry: custExpiry })
          }
          style={{ minWidth: 160, maxWidth: '100%' }}
          options={PLAN_IDS.map((id) => ({ value: id, label: planDisplayName(id, plans) }))}
        />
        <Select
          aria-label={t('admin.cust.allExpiry')}
          placeholder={t('admin.cust.allExpiry')}
          value={custExpiry}
          allowClear
          onChange={(v) =>
            applyCustFilters({ q: custQ, status: custStatus, plan: custPlan, expiry: v })
          }
          style={{ minWidth: 190, maxWidth: '100%' }}
          options={[
            { value: 'expiring_7', label: t('admin.cust.expiry.expiring7') },
            { value: 'expiring_30', label: t('admin.cust.expiry.expiring30') },
            { value: 'expired', label: t('admin.cust.expiry.expired') },
            { value: 'no_expiry', label: t('admin.cust.expiry.noExpiry') },
          ]}
        />
        <Button
          disabled={!custFiltersActive && !custSearch}
          onClick={clearCustFilters}
        >
          {t('admin.cust.clearFilters')}
        </Button>
        <Button
          loading={exportBusy}
          disabled={exportBusy}
          onClick={() => void exportCustomersCsv()}
        >
          {t('admin.cust.exportCsv')}
        </Button>
      </Space>
      {custFiltersActive && (
        <Typography.Text type="secondary" style={{ display: 'block', marginBottom: 12 }}>
          {t('admin.cust.filteredCount', { count: customers.length })}
        </Typography.Text>
      )}
      {custError && (
        <NoticeText tone="error" text={custError} />
      )}
      {isPhone ? (
        (loading || custLoading) && customers.length === 0 ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : customers.length ? (
          customers.map(customerCard)
        ) : error || custError ? null : custFiltersActive ? (
          emptyBlock(t('admin.cust.emptyFilteredTitle'), t('admin.cust.emptyFilteredText'))
        ) : (
          emptyBlock(t('admin.emptyCustomersTitle'), t('admin.emptyCustomersText'))
        )
      ) : (
        <Table<Customer>
          rowKey="id"
          loading={loading || custLoading}
          pagination={TABLE_PAGINATION}
          scroll={{ x: 1080 }}
          dataSource={customers}
          locale={{
            emptyText:
              error || custError
                ? null
                : custFiltersActive
                  ? emptyBlock(t('admin.cust.emptyFilteredTitle'), t('admin.cust.emptyFilteredText'))
                  : emptyBlock(t('admin.emptyCustomersTitle'), t('admin.emptyCustomersTextShort')),
          }}
          columns={[
            {
              title: t('admin.col.customer'),
              width: 250,
              render: (_, c) => (
                <Space direction="vertical" size={0}>
                  <Typography.Text strong>{c.name}</Typography.Text>
                  {c.email && (
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {c.email}
                    </Typography.Text>
                  )}
                  {instanceLimitLine(c)}
                  {rateLimitLine(c)}
                </Space>
              ),
            },
            {
              title: t('common.plan'),
              dataIndex: 'plan',
              width: 130,
              render: (plan: string) => planDisplayName(plan, plans),
            },
            {
              title: t('common.instance'),
              width: 180,
              render: (_, c) =>
                t('admin.instancesShort', {
                  used: c.instances_used,
                  limit: c.instance_limit,
                  connected: c.instances_connected,
                }),
            },
            {
              title: t('admin.col.subscription'),
              width: 230,
              render: (_, c) => {
                const tag = statusTag[c.subscription_status];
                return (
                  <Space direction="vertical" size={0}>
                    <StatusTag color={tag.color}>{t(tag.label)}</StatusTag>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {t('admin.ends', { date: formatDate(c.subscription_ends_at) })}
                      {c.subscription_status === 'grace' &&
                        ` · ${t('admin.grace', { date: formatDate(c.grace_ends_at) })}`}
                    </Typography.Text>
                  </Space>
                );
              },
            },
            {
              title: t('common.action'),
              width: 210,
              render: (_, c) => customerActions(c),
            },
          ]}
        />
      )}
    </Card>
  );

  const instanceCard = (inst: AdminInstance) => (
    <div key={inst.id} style={{ padding: '12px 0', borderBottom: '1px solid #e3e8ea' }}>
      <Space direction="vertical" size={4} style={{ width: '100%' }}>
        <Space wrap>
          <Typography.Text strong>{inst.name || 'Instance'}</Typography.Text>
          <StateTag state={inst.state} detail={inst.detail} />
          {instanceActions(inst)}
        </Space>
        <Typography.Text type="secondary">
          {inst.customer_name} ({planDisplayName(inst.customer_plan, plans)})
          {inst.phone ? ` · ${inst.phone}` : ''}
        </Typography.Text>
        {inst.detail && <Typography.Text type="secondary">{inst.detail}</Typography.Text>}
        {inst.state === 'restricted' && inst.restricted_until && (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t('common.restrictedUntil', { time: formatDateTime(inst.restricted_until) })}
          </Typography.Text>
        )}
        {lastDisconnectLine(inst, t, formatDateTime)}
      </Space>
    </div>
  );

  const instancesSection = (
    <Card title={t('admin.allInstances')}>
      <Space wrap size={10} style={{ marginBottom: 16 }}>
        <Select
          aria-label={t('admin.inst.filterLabel')}
          value={instanceFilter}
          onChange={(v) => void changeInstanceFilter(v)}
          style={{ minWidth: 190 }}
          options={[
            { value: '', label: t('admin.inst.allStates') },
            { value: 'connected', label: t('state.connected') },
            { value: 'restricted', label: t('admin.inst.restrictedBan') },
            { value: 'disconnected', label: t('state.disconnected') },
            { value: 'logged-out', label: t('state.loggedOut') },
            { value: 'link-pending', label: t('state.linkPending') },
            { value: 'created', label: t('state.created') },
            { value: 'closed', label: t('state.closed') },
          ]}
        />
        {/* Rok/ban wale alag se ek dabane par — sabse zaroori suchi. */}
        <Button
          danger={instanceFilter !== 'restricted'}
          type={instanceFilter === 'restricted' ? 'primary' : 'default'}
          onClick={() =>
            void changeInstanceFilter(instanceFilter === 'restricted' ? '' : 'restricted')
          }
        >
          {t('admin.inst.restrictedBanCount', { count: restrictedCount })}
        </Button>
      </Space>
      {isPhone ? (
        loading && instances.length === 0 ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : instances.length ? (
          instances.map(instanceCard)
        ) : error ? null : instanceFilter ? (
          emptyBlock(t('admin.inst.emptyFilteredTitle'), t('admin.inst.emptyFilteredText'))
        ) : (
          emptyBlock(t('admin.emptyInstancesTitle'), t('admin.emptyInstancesText'))
        )
      ) : (
        <Table<AdminInstance>
          rowKey="id"
          loading={loading}
          pagination={TABLE_PAGINATION}
          scroll={{ x: 980 }}
          dataSource={instances}
          locale={{
            emptyText: error
              ? null
              : instanceFilter
                ? emptyBlock(t('admin.inst.emptyFilteredTitle'), t('admin.inst.emptyFilteredText'))
                : emptyBlock(t('admin.emptyInstancesTitle'), t('admin.emptyInstancesText')),
          }}
          columns={[
            { title: t('common.instance'), dataIndex: 'name', width: 190 },
            {
              title: t('admin.col.customer'),
              width: 210,
              render: (_, inst) =>
                `${inst.customer_name} (${planDisplayName(inst.customer_plan, plans)})`,
            },
            {
              title: t('common.number'),
              width: 150,
              dataIndex: 'phone',
              render: (phone: string) => phone || '—',
            },
            {
              title: t('common.status'),
              width: 150,
              render: (_, inst) => <StateTag state={inst.state} detail={inst.detail} />,
            },
            {
              title: t('common.info'),
              dataIndex: 'detail',
              render: (detail: string, inst) => {
                const disconnect = lastDisconnectLine(inst, t, formatDateTime);
                return (
                  <Space direction="vertical" size={0}>
                    {/* detail na ho aur disconnect line ho to khali '—' ka shor nahi */}
                    {(detail || !disconnect) && <span>{detail || '—'}</span>}
                    {inst.state === 'restricted' && inst.restricted_until && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('common.restrictedUntil', { time: formatDateTime(inst.restricted_until) })}
                      </Typography.Text>
                    )}
                    {disconnect}
                  </Space>
                );
              },
            },
            {
              title: t('common.action'),
              width: 80,
              render: (_, inst) => instanceActions(inst),
            },
          ]}
        />
      )}
    </Card>
  );

  const messagesSection = (
    <Card title={t('admin.tab.messages')}>
      <Space wrap size={10} style={{ marginBottom: 16 }}>
        <Input.Search
          placeholder={t('admin.msg.searchPlaceholder')}
          value={msgSearch}
          onChange={(e) => setMsgSearch(e.target.value)}
          onSearch={(v) => {
            setMsgQ(v.trim());
            setMsgPage(1);
          }}
          allowClear
          style={{ width: 240, maxWidth: '100%' }}
        />
        <Select
          aria-label={t('admin.col.customer')}
          placeholder={t('admin.msg.allCustomers')}
          value={msgCustomer}
          allowClear
          showSearch
          optionFilterProp="label"
          onChange={(v) => {
            setMsgCustomer(v);
            setMsgPage(1);
          }}
          style={{ minWidth: 180 }}
          options={customersAll.map((c) => ({ value: c.id, label: c.name }))}
        />
        <Select
          aria-label={t('common.instance')}
          placeholder={t('admin.msg.allInstances')}
          value={msgInstance}
          allowClear
          showSearch
          optionFilterProp="label"
          onChange={(v) => {
            setMsgInstance(v);
            setMsgPage(1);
          }}
          style={{ minWidth: 180 }}
          options={instancesAll.map((i) => ({
            value: i.id,
            label: `${i.name || 'Instance'} — ${i.customer_name}`,
          }))}
        />
        <Select
          aria-label={t('common.status')}
          placeholder={t('admin.msg.allStatuses')}
          value={msgStatus}
          allowClear
          onChange={(v) => {
            setMsgStatus(v);
            setMsgPage(1);
          }}
          style={{ minWidth: 160 }}
          options={(['queued', 'sending', 'sent', 'failed'] as const).map((s) => ({
            value: s,
            label: t(`admin.msg.status.${s}` as MessageKey),
          }))}
        />
      </Space>
      {msgError && (
        <NoticeText tone="error" text={msgError} />
      )}
      {isPhone ? (
        msgLoading && messages.length === 0 ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : messages.length ? (
          <>
            {messages.map((m) => (
              <div key={m.id} style={{ padding: '12px 0', borderBottom: '1px solid #e3e8ea' }}>
                <Space direction="vertical" size={4} style={{ width: '100%' }}>
                  <Space wrap>
                    <Typography.Text strong>{m.to || '—'}</Typography.Text>
                    {messageStatusTag(m.status, t)}
                    <Typography.Text type="secondary">{messageKindText(m.kind, lang)}</Typography.Text>
                  </Space>
                  <Typography.Text type="secondary">
                    {m.customer_name || '—'} · {m.instance_name || '—'}
                  </Typography.Text>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {formatDateTime(m.created_at)}
                    {m.sent_at ? ` · ${t('admin.msg.col.sentAt')}: ${formatDateTime(m.sent_at)}` : ''}
                  </Typography.Text>
                  {m.error && (
                    <Typography.Text type="danger" style={{ overflowWrap: 'anywhere' }}>
                      {m.error}
                    </Typography.Text>
                  )}
                </Space>
              </div>
            ))}
            <Pagination
              current={msgPage}
              pageSize={PAGE_SIZE}
              total={msgTotal}
              hideOnSinglePage
              showSizeChanger={false}
              onChange={setMsgPage}
              style={{ textAlign: 'center' }}
            />
          </>
        ) : msgError ? null : (
          emptyBlock(t('admin.msg.emptyTitle'), t('admin.msg.emptyText'))
        )
      ) : (
        <Table<AdminMessage>
          rowKey="id"
          loading={msgLoading}
          scroll={{ x: 1120 }}
          dataSource={messages}
          pagination={{
            current: msgPage,
            pageSize: PAGE_SIZE,
            total: msgTotal,
            hideOnSinglePage: true,
            showSizeChanger: false,
            onChange: setMsgPage,
          }}
          locale={{
            emptyText: msgError
              ? null
              : emptyBlock(t('admin.msg.emptyTitle'), t('admin.msg.emptyText')),
          }}
          columns={[
            {
              title: t('admin.msg.col.time'),
              width: 170,
              render: (_, m) => formatDateTime(m.created_at),
            },
            { title: t('admin.col.customer'), dataIndex: 'customer_name', width: 170 },
            { title: t('common.instance'), dataIndex: 'instance_name', width: 160 },
            { title: t('admin.msg.col.to'), dataIndex: 'to', width: 150 },
            { title: t('admin.msg.col.kind'), width: 110, render: (_, m) => messageKindText(m.kind, lang) },
            {
              title: t('common.status'),
              width: 130,
              render: (_, m) => messageStatusTag(m.status, t),
            },
            {
              title: t('admin.msg.col.error'),
              render: (_, m) =>
                m.error ? (
                  <Typography.Text type="danger">{m.error}</Typography.Text>
                ) : (
                  '—'
                ),
            },
            {
              title: t('admin.msg.col.sentAt'),
              width: 170,
              render: (_, m) => (m.sent_at ? formatDateTime(m.sent_at) : '—'),
            },
          ]}
        />
      )}
    </Card>
  );

  const queueSection = (
    <Space direction="vertical" size="large" style={{ width: '100%' }}>
      <Card title={t('admin.queue.title')}>
        {queueError && (
          <NoticeText tone="error" text={queueError} />
        )}
        {queueLoading && !queue ? (
          <div className="wx-skeleton-queue">
            <Skeleton active paragraph={{ rows: 2 }} />
          </div>
        ) : (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <Space wrap size={12}>
              <StatusTag color={queue?.paused ? 'error' : 'success'}>
                {queue?.paused ? t('admin.queue.paused') : t('admin.queue.running')}
              </StatusTag>
              <Typography.Text type="secondary">
                {queue?.paused ? t('admin.queue.pausedNote') : t('admin.queue.runningNote')}
              </Typography.Text>
            </Space>
            <Typography.Text>
              {t('admin.queue.queued')}: <strong>{queue?.queued ?? '—'}</strong>
              {'  ·  '}
              {t('admin.queue.sending')}: <strong>{queue?.sending ?? '—'}</strong>
            </Typography.Text>
            {queue?.paused ? (
              <Button
                type="primary"
                      loading={queueBusy}
                onClick={() => void setQueuePaused(false)}
              >
                {t('admin.queue.resume')}
              </Button>
            ) : (
              <Button
                danger
                      loading={queueBusy}
                disabled={!queue}
                onClick={pauseQueue}
              >
                {t('admin.queue.pause')}
              </Button>
            )}
          </Space>
        )}
      </Card>

      <Card title={t('admin.whDel.title')}>
        <Space wrap size={10} style={{ marginBottom: 16 }}>
          <Select
            aria-label={t('common.status')}
            placeholder={t('admin.whDel.allStatuses')}
            value={delStatus}
            allowClear
            onChange={(v) => {
              setDelStatus(v);
              setDelPage(1);
            }}
            style={{ minWidth: 170 }}
            options={[
              { value: 'failed', label: t('admin.whDel.status.failed') },
              { value: 'dropped', label: t('admin.whDel.status.dropped') },
              { value: 'delivered', label: t('admin.whDel.status.delivered') },
              { value: 'pending', label: t('admin.whDel.status.pending') },
            ]}
          />
          <Button
            danger={delStatus !== 'failed'}
            type={delStatus === 'failed' ? 'primary' : 'default'}
            onClick={() => {
              setDelStatus(delStatus === 'failed' ? undefined : 'failed');
              setDelPage(1);
            }}
          >
            {t('admin.whDel.failedOnly')}
          </Button>
        </Space>
        {delError && (
          <NoticeText tone="error" text={delError} />
        )}
        {isPhone ? (
          delLoading && deliveries.length === 0 ? (
            <Skeleton active paragraph={{ rows: 3 }} />
          ) : deliveries.length ? (
            <>
              {deliveries.map((d) => (
                <div
                  key={d.id}
                  style={{ padding: '12px 0', borderBottom: '1px solid #e3e8ea' }}
                  className={
                    ['failed', 'error', 'dead', 'dropped'].includes(d.status.toLowerCase())
                      ? 'wx-card-failed'
                      : undefined
                  }
                >
                  <Space direction="vertical" size={4} style={{ width: '100%' }}>
                    <Space wrap>
                      <Typography.Text strong>{webhookEventText(d.event, lang)}</Typography.Text>
                      {deliveryStatusTag(d.status, t)}
                    </Space>
                    <Typography.Text type="secondary">
                      {d.instance_name || '—'} · {t('admin.whDel.col.attempts')}: {d.attempts}
                    </Typography.Text>
                    {d.event_id && (
                      <Typography.Text
                        type="secondary"
                        style={{ fontSize: 12, wordBreak: 'break-all' }}
                      >
                        {t('admin.whDel.col.eventId')}: <span title={d.event_id}>{shortId(d.event_id)}</span>
                      </Typography.Text>
                    )}
                    <Typography.Text
                      type="secondary"
                      style={{ fontSize: 12, wordBreak: 'break-all' }}
                    >
                      {d.url}
                    </Typography.Text>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {formatDateTime(d.updated_at)}
                    </Typography.Text>
                    {d.last_error && (
                      <Typography.Text type="danger" style={{ overflowWrap: 'anywhere' }}>
                        {webhookErrorText(d.last_error, lang)}
                      </Typography.Text>
                    )}
                  </Space>
                </div>
              ))}
              <Pagination
                current={delPage}
                pageSize={PAGE_SIZE}
                total={delTotal}
                hideOnSinglePage
                showSizeChanger={false}
                onChange={setDelPage}
                style={{ textAlign: 'center' }}
              />
            </>
          ) : delError ? null : (
            emptyBlock(t('admin.whDel.emptyTitle'), t('admin.whDel.emptyText'))
          )
        ) : (
          <Table<WebhookDelivery>
            rowKey="id"
            loading={delLoading}
            scroll={{ x: 1080 }}
            dataSource={deliveries}
            rowClassName={(d) =>
              ['failed', 'error', 'dead', 'dropped'].includes(d.status.toLowerCase()) ? 'wx-row-failed' : ''
            }
            pagination={{
              current: delPage,
              pageSize: PAGE_SIZE,
              total: delTotal,
              hideOnSinglePage: true,
              showSizeChanger: false,
              onChange: setDelPage,
            }}
            locale={{
              emptyText: delError
                ? null
                : emptyBlock(t('admin.whDel.emptyTitle'), t('admin.whDel.emptyText')),
            }}
            columns={[
              {
                title: t('admin.whDel.col.time'),
                width: 170,
                render: (_, d) => formatDateTime(d.updated_at),
              },
              { title: t('common.instance'), dataIndex: 'instance_name', width: 160 },
              {
                title: t('admin.whDel.col.event'),
                width: 200,
                render: (_, d) => (
                  <Space direction="vertical" size={0}>
                    <span>{webhookEventText(d.event, lang)}</span>
                    {d.event_id && (
                      <Typography.Text
                        type="secondary"
                        style={{ fontSize: 12, wordBreak: 'break-all' }}
                      >
                        {t('admin.whDel.col.eventId')}: <span title={d.event_id}>{shortId(d.event_id)}</span>
                      </Typography.Text>
                    )}
                  </Space>
                ),
              },
              {
                title: t('admin.whDel.col.url'),
                dataIndex: 'url',
                width: 240,
                ellipsis: true,
              },
              {
                title: t('common.status'),
                width: 130,
                render: (_, d) => deliveryStatusTag(d.status, t),
              },
              { title: t('admin.whDel.col.attempts'), dataIndex: 'attempts', width: 100 },
              {
                title: t('admin.whDel.col.error'),
                render: (_, d) =>
                  d.last_error ? (
                    <Typography.Text type="danger">{webhookErrorText(d.last_error, lang)}</Typography.Text>
                  ) : (
                    '—'
                  ),
              },
            ]}
          />
        )}
      </Card>
    </Space>
  );

  const systemSection = (
    <Collapse
      className="wx-collapse"
      defaultActiveKey={['audit']}
      items={[
        {
          key: 'announcement',
          label: <span className="sf-collapse-label">{t('admin.system.announcement.title')}{annActive ? <span style={{ color: '#8a5a12', fontWeight: 600 }}> · {t('admin.system.on')}</span> : null}</span>,
          children: <>
            {annError && (
              <NoticeText tone="error" text={annError} />
            )}
            <Space direction="vertical" size={14} style={{ width: '100%' }}>
              <Typography.Text type="secondary">
                {t('admin.system.announcement.help')}
              </Typography.Text>
              <Field id="admin-ann-title" label={t('admin.system.announcement.titleLabel')}>
                <Input
                  id="admin-ann-title"
                  placeholder={t('admin.system.announcement.titlePlaceholder')}
                  value={annTitle}
                  onChange={(e) => setAnnTitle(e.target.value)}
                />
              </Field>
              <Field id="admin-ann-body" label={t('admin.system.announcement.bodyLabel')}>
                <Input.TextArea
                  id="admin-ann-body"
                  placeholder={t('admin.system.announcement.bodyPlaceholder')}
                  value={annBody}
                  onChange={(e) => setAnnBody(e.target.value)}
                  rows={3}
                />
              </Field>
              <Space size={10}>
                <Switch
                  checked={annActive}
                  onChange={setAnnActive}
                  aria-label={t('admin.system.announcement.activeLabel')}
                />
                <Typography.Text>{t('admin.system.announcement.activeLabel')}</Typography.Text>
              </Space>
              {annUpdated && (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {t('admin.system.announcement.updatedAt', {
                    time: formatDateTime(annUpdated),
                  })}
                </Typography.Text>
              )}
              <Space wrap>
                <Button
                  type="primary"
                  loading={annSaving}
                  disabled={!annTitle.trim() || !annBody.trim()}
                  onClick={() => void saveAnnouncement()}
                >
                  {t('common.save')}
                </Button>
                <Button danger disabled={!annExists || annSaving} onClick={removeAnnouncement}>
                  {t('admin.system.announcement.remove')}
                </Button>
              </Space>
            </Space>
          </>,
        },
        {
          key: 'settings',
          label: <span className="sf-collapse-label">{t('admin.system.settings.title')} <RiskTag kind="highRisk" />{maintenanceMode ? <span style={{ color: '#b3372c', fontWeight: 600 }}> · {t('admin.system.settings.maintenanceLabel')}</span> : null}{!signupEnabled ? <span style={{ color: '#8a5a12', fontWeight: 600 }}> · {t('admin.system.settings.signupLabel')}: {t('admin.system.off')}</span> : null}</span>,
          children: <>
              {settingsError && (
                <NoticeText tone="error" text={settingsError} />
              )}
              <Space direction="vertical" size={14} style={{ width: '100%' }}>
                <Field
                  id="admin-send-interval"
                  label={t('admin.system.settings.sendIntervalLabel')}
                >
                  <InputNumber
                    id="admin-send-interval"
                    min={0}
                    max={60000}
                    step={100}
                    precision={0}
                    value={sendInterval}
                    onChange={(v) => setSendInterval(v)}
                    style={{ width: 200, maxWidth: '100%' }}
                  />
                </Field>
                <Typography.Text type="secondary">
                  {t('admin.system.settings.sendIntervalHelp')}
                </Typography.Text>
                <Space direction="vertical" size={4} style={{ width: '100%' }}>
                  <Space size={10}>
                    <Switch
                      checked={signupEnabled}
                      onChange={setSignupEnabled}
                      aria-label={t('admin.system.settings.signupLabel')}
                    />
                    <Typography.Text>{t('admin.system.settings.signupLabel')}</Typography.Text>
                  </Space>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {t('admin.system.settings.signupHelp')}
                  </Typography.Text>
                </Space>
                <Space direction="vertical" size={4} style={{ width: '100%' }}>
                  <Space size={10}>
                    <Switch
                      className="wx-risk-switch"
                      checked={maintenanceMode}
                      onChange={onMaintenanceToggle}
                      aria-label={t('admin.system.settings.maintenanceLabel')}
                    />
                    <Typography.Text strong className="wx-risk-text">{t('admin.system.settings.maintenanceLabel')}</Typography.Text>
                  </Space>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {t('admin.system.settings.maintenanceHelp')}
                  </Typography.Text>
                </Space>
                {maintenanceMode && (
                  <NoticeText
                    tone="warning"
                    text={t('admin.system.settings.maintenanceConfirmText')}
                  />
                )}
                <Button type="primary" loading={settingsSaving} onClick={() => void saveSettings()}>
                  {t('common.save')}
                </Button>
              </Space>
            </>,
        },
        {
          key: 'backup',
          label: <span className="sf-collapse-label">{t('admin.system.backup.title')} <RiskTag kind="confidential" /></span>,
          children: <>
              <Space direction="vertical" size={14} style={{ width: '100%' }}>
                <Typography.Text type="secondary">{t('admin.system.backup.text')}</Typography.Text>
                <Button
                  danger
                          loading={backupBusy}
                  onClick={downloadBackup}
                >
                  {t('admin.system.backup.download')}
                </Button>
              </Space>
            </>,
        },
        {
          key: 'prices',
          label: <span className="sf-collapse-label">{t('admin.system.prices.title')} <RiskTag kind="highRisk" /></span>,
          children: <>
        {pricesError && (
          <NoticeText tone="error" text={pricesError} />
        )}
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <Typography.Text type="secondary">{t('admin.system.prices.help')}</Typography.Text>
          {PLAN_IDS.map((id) => (
            <Row key={id} gutter={[12, 8]} align="middle">
              <Col xs={24} sm={6}>
                <Typography.Text strong>{planDisplayName(id, plans)}</Typography.Text>
              </Col>
              <Col xs={12} sm={6}>
                <Field
                  id={`admin-price-amount-${id}`}
                  label={t('admin.system.prices.amountLabel')}
                >
                  <InputNumber
                    id={`admin-price-amount-${id}`}
                    min={0}
                    placeholder={t('admin.system.prices.notSet')}
                    value={prices[id].amount}
                    onChange={(v) =>
                      setPrices((prev) => ({ ...prev, [id]: { ...prev[id], amount: v } }))
                    }
                    style={{ width: '100%' }}
                  />
                </Field>
              </Col>
              <Col xs={12} sm={6}>
                <Field
                  id={`admin-price-currency-${id}`}
                  label={t('admin.system.prices.currencyLabel')}
                >
                  <Input
                    id={`admin-price-currency-${id}`}
                    placeholder={t('admin.system.prices.currencyPlaceholder')}
                    maxLength={8}
                    value={prices[id].currency}
                    onChange={(e) =>
                      setPrices((prev) => ({
                        ...prev,
                        [id]: { ...prev[id], currency: e.target.value.toUpperCase() },
                      }))
                    }
                  />
                </Field>
              </Col>
            </Row>
          ))}
          <Button type="primary" loading={pricesSaving} onClick={() => void savePrices()}>
            {t('common.save')}
          </Button>
        </Space>
      </>,
        },
        {
          key: 'audit',
          label: <span className="sf-collapse-label">{t('admin.system.audit.title')}{auditTotal ? <span style={{ color: '#5c6f76' }}> ({auditTotal})</span> : null}</span>,
          children: <>
        {/* Audit chhantni — khoj, karne wala, karvaai; Apply par
            pehle page se chhanti suchi aati hai. Phone par lapet jata hai. */}
        <Space wrap size={10} style={{ marginBottom: 12 }}>
          <Input
            placeholder={t('admin.system.audit.searchPlaceholder')}
            aria-label={t('admin.system.audit.searchPlaceholder')}
            value={auditSearchInput}
            onChange={(e) => setAuditSearchInput(e.target.value)}
            onPressEnter={applyAuditFilters}
            allowClear
            style={{ width: 240, maxWidth: '100%' }}
          />
          <Input
            placeholder={t('admin.system.audit.actorPlaceholder')}
            aria-label={t('admin.system.audit.col.actor')}
            value={auditActorInput}
            onChange={(e) => setAuditActorInput(e.target.value)}
            onPressEnter={applyAuditFilters}
            allowClear
            style={{ width: 170, maxWidth: '100%' }}
          />
          <Input
            placeholder={t('admin.system.audit.actionPlaceholder')}
            aria-label={t('admin.system.audit.col.action')}
            value={auditActionInput}
            onChange={(e) => setAuditActionInput(e.target.value)}
            onPressEnter={applyAuditFilters}
            allowClear
            style={{ width: 170, maxWidth: '100%' }}
          />
          <Button type="primary" onClick={applyAuditFilters}>
            {t('common.apply')}
          </Button>
          <Button
              disabled={
              !auditFiltersActive && !auditSearchInput && !auditActorInput && !auditActionInput
            }
            onClick={clearAuditFilters}
          >
            {t('admin.cust.clearFilters')}
          </Button>
        </Space>
        {auditFiltersActive && (
          <Typography.Text type="secondary" style={{ display: 'block', marginBottom: 12 }}>
            {t('admin.system.audit.filteredCount', { count: auditTotal })}
          </Typography.Text>
        )}
        {auditError && (
          <NoticeText tone="error" text={auditError} />
        )}
        {isPhone ? (
          auditLoading && audit.length === 0 ? (
            <Skeleton active paragraph={{ rows: 3 }} />
          ) : audit.length ? (
            <>
              {audit.map((entry) => (
                <div key={entry.id} style={{ padding: '12px 0', borderBottom: '1px solid #e3e8ea' }}>
                  <Space direction="vertical" size={4} style={{ width: '100%' }}>
                    <Space wrap>
                      <Typography.Text strong>{auditActionText(entry.action, lang)}</Typography.Text>
                      <Typography.Text type="secondary" title={entry.actor}>{auditActorText(entry.actor, lang)}</Typography.Text>
                    </Space>
                    {entry.target && (
                      <Typography.Text
                        type="secondary"
                        style={{ overflowWrap: 'anywhere' }}
                        title={entry.target}
                      >
                        {auditTargetText(entry.target, lang)}
                      </Typography.Text>
                    )}
                    {entry.detail && (
                      <Typography.Text style={{ overflowWrap: 'anywhere' }}>
                        {auditDetailText(entry.detail, lang)}
                      </Typography.Text>
                    )}
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {formatDateTime(entry.created_at)}
                    </Typography.Text>
                  </Space>
                </div>
              ))}
              <Pagination
                current={auditPage}
                pageSize={PAGE_SIZE}
                total={auditTotal}
                hideOnSinglePage
                showSizeChanger={false}
                onChange={setAuditPage}
                style={{ textAlign: 'center' }}
              />
            </>
          ) : auditError ? null : auditFiltersActive ? (
            emptyBlock(
              t('admin.system.audit.emptyFilteredTitle'),
              t('admin.system.audit.emptyFilteredText'),
            )
          ) : (
            emptyBlock(t('admin.system.audit.emptyTitle'), t('admin.system.audit.emptyText'))
          )
        ) : (
          <Table<AuditEntry>
            rowKey="id"
            loading={auditLoading}
            scroll={{ x: 980 }}
            dataSource={audit}
            pagination={{
              current: auditPage,
              pageSize: PAGE_SIZE,
              total: auditTotal,
              hideOnSinglePage: true,
              showSizeChanger: false,
              onChange: setAuditPage,
            }}
            locale={{
              emptyText: auditError
                ? null
                : auditFiltersActive
                  ? emptyBlock(
                      t('admin.system.audit.emptyFilteredTitle'),
                      t('admin.system.audit.emptyFilteredText'),
                    )
                  : emptyBlock(t('admin.system.audit.emptyTitle'), t('admin.system.audit.emptyText')),
            }}
            columns={[
              {
                title: t('admin.system.audit.col.time'),
                width: 170,
                render: (_, entry) => formatDateTime(entry.created_at),
              },
              {
                title: t('admin.system.audit.col.actor'),
                width: 180,
                render: (_, entry) => (
                  <span title={entry.actor}>{auditActorText(entry.actor, lang)}</span>
                ),
              },
              {
                title: t('admin.system.audit.col.action'),
                width: 200,
                render: (_, entry) => auditActionText(entry.action, lang),
              },
              {
                title: t('admin.system.audit.col.target'),
                width: 200,
                render: (_, entry) => (
                  <span title={entry.target}>{auditTargetText(entry.target, lang)}</span>
                ),
              },
              {
                title: t('admin.system.audit.col.detail'),
                render: (_, entry) => auditDetailText(entry.detail, lang),
              },
            ]}
          />
        )}
      </>,
        },
      ]}
    />
  );

  return (
    <Space direction="vertical" size="large" style={{ width: '100%' }}>
      {!apiKey && <NoticeText tone="warning" text={t('admin.noIdentity')} />}
      {error && <NoticeText tone="error" text={error} />}

      {/* Admin ke hisse yahan alag tabs/⋮ me nahi hain — phone par
          upar nav ke maujooda ⋮ dropdown se, desktop par sidebar
          se badalte hain. Chuna hissa shirshak me dikhta hai. */}
      <div className="wx-admin-intro">
        <div className="wx-admin-intro-main">
          <div className="wx-section-title">
            {t(adminSections.find((section) => section.key === activeTab)?.label ?? 'admin.tab.overview')}
          </div>
          <p className="wx-admin-intro-text">
            {t(adminSections.find((section) => section.key === activeTab)?.intro ?? 'admin.intro.overview')}
          </p>
        </div>
        <Button
          className="wx-admin-intro-refresh"
          onClick={refreshActiveTab}
          loading={loading}
        >
          {t('common.refresh')}
        </Button>
      </div>

      {activeTab === 'customers'
        ? customersSection
        : activeTab === 'instances'
          ? instancesSection
          : activeTab === 'messages'
            ? messagesSection
            : activeTab === 'queue'
              ? queueSection
              : activeTab === 'system'
                ? systemSection
                : overviewSection}

      <Modal
        title={t('admin.create.title')}
        open={createOpen}
        onCancel={closeCreateModal}
        footer={
          newKey
            ? [
                <Button key="close" onClick={closeCreateModal}>
                  {t('common.close')}
                </Button>,
                <Button
                  key="copy"
                  type="primary"
                  icon={keyCopied ? <CheckOutlined /> : <CopyOutlined />}
                  onClick={copyNewKey}
                >
                  {keyCopied ? t('keys.copied') : t('keys.copyKey')}
                </Button>,
              ]
            : undefined
        }
        maskClosable={!newKey}
        onOk={() => void createCustomer()}
        okText={t('admin.create.ok')}
        cancelText={t('common.cancel')}
        confirmLoading={creating}
        okButtonProps={{ disabled: !createName.trim() }}
        width="min(520px, calc(100vw - 32px))"
      >
        {newKey ? (
          <Space direction="vertical" style={{ width: '100%' }}>
            <NoticeText tone="success" text={t('admin.create.doneAlert')} />
            <Typography.Text copyable code style={{ wordBreak: 'break-all' }}>
              {newKey}
            </Typography.Text>
          </Space>
        ) : (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <Field id="admin-create-name" label={t('admin.create.nameLabel')}>
              <Input
                id="admin-create-name"
                placeholder={t('admin.create.namePlaceholder')}
                value={createName}
                onChange={(e) => setCreateName(e.target.value)}
              />
            </Field>
            <Field id="admin-create-plan" label={t('admin.create.planLabel')}>
              <Select
                id="admin-create-plan"
                style={{ width: '100%' }}
                value={createPlan}
                onChange={setCreatePlan}
                options={planOptions}
              />
            </Field>
            <Field id="admin-create-ends" label={t('admin.create.endsLabel')}>
              <DatePicker
                id="admin-create-ends"
                style={{ width: '100%' }}
                value={createEnds}
                onChange={setCreateEnds}
                placeholder={t('admin.create.endsPlaceholder')}
              />
            </Field>
          </Space>
        )}
      </Modal>

      <Modal
        title={
          editTarget ? t('admin.edit.title', { name: editTarget.name }) : t('admin.edit.titlePlain')
        }
        open={editTarget !== null}
        onCancel={() => setEditTarget(null)}
        onOk={() => void saveEdit()}
        okText={t('admin.edit.save')}
        cancelText={t('common.cancel')}
        confirmLoading={saving}
        width="min(520px, calc(100vw - 32px))"
      >
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <Field id="admin-edit-name" label={t('admin.edit.nameLabel')}>
            <Input
              id="admin-edit-name"
              placeholder={t('admin.create.namePlaceholder')}
              value={editName}
              onChange={(e) => setEditName(e.target.value)}
              autoComplete="off"
            />
          </Field>
          <Field id="admin-edit-email" label={t('admin.edit.emailLabel')}>
            <Input
              id="admin-edit-email"
              placeholder={t('login.emailPlaceholder')}
              value={editEmail}
              onChange={(e) => setEditEmail(e.target.value)}
              autoComplete="off"
              inputMode="email"
            />
          </Field>
          <Typography.Text type="secondary" style={{ fontSize: 12, marginTop: -8 }}>
            {t('admin.edit.emailHelp')}
          </Typography.Text>
          <Field id="admin-edit-plan" label={t('admin.edit.planLabel')}>
            <Select
              id="admin-edit-plan"
              style={{ width: '100%' }}
              value={editPlan}
              onChange={setEditPlan}
              options={planOptions}
            />
          </Field>
          <Field id="admin-edit-status" label={t('admin.edit.statusLabel')}>
            <Select
              id="admin-edit-status"
              style={{ width: '100%' }}
              value={editStatus}
              onChange={setEditStatus}
              options={[
                { value: 'active', label: t('admin.edit.statusActive') },
                { value: 'suspended', label: t('admin.edit.statusSuspended') },
                { value: 'cancelled', label: t('admin.edit.statusCancelled') },
              ]}
            />
          </Field>
          <Field id="admin-edit-ends" label={t('admin.edit.endsLabel')}>
            <DatePicker
              id="admin-edit-ends"
              style={{ width: '100%' }}
              value={editEnds}
              onChange={setEditEnds}
              placeholder={t('admin.edit.endsPlaceholder')}
            />
          </Field>
        </Space>
      </Modal>

      {/* Customer hatana — naam likhkar pushti, galti se dabne par nahi hoga. */}
      <Modal
        className="wx-risk-modal"
        title={
          deleteTarget
            ? t('admin.deleteCustomer.title', { name: deleteTarget.name })
            : t('admin.action.deleteCustomer')
        }
        open={deleteTarget !== null}
        onCancel={() => setDeleteTarget(null)}
        onOk={() => void deleteCustomer()}
        okText={t('admin.deleteCustomer.ok')}
        okButtonProps={{
          danger: true,
          disabled: !deleteTarget || deleteName.trim() !== deleteTarget.name,
        }}
        cancelText={t('common.cancel')}
        confirmLoading={deleting}
        width="min(520px, calc(100vw - 32px))"
      >
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <NoticeText tone="error" text={t('admin.deleteCustomer.text')} />
          <Field id="admin-delete-name" label={t('admin.deleteCustomer.typeLabel')}>
            <Input
              id="admin-delete-name"
              placeholder={t('admin.deleteCustomer.typePlaceholder')}
              value={deleteName}
              onChange={(e) => setDeleteName(e.target.value)}
              autoComplete="off"
            />
          </Field>
        </Space>
      </Modal>

      <Modal
        className="wx-risk-modal"
        title={
          resetTarget
            ? t('admin.resetPw.title', { name: resetTarget.name })
            : t('admin.action.resetPassword')
        }
        open={resetTarget !== null}
        onCancel={closeResetModal}
        footer={
          tempPassword
            ? [
                <Button key="close" onClick={closeResetModal}>
                  {t('common.close')}
                </Button>,
                <Button
                  key="copy"
                  type="primary"
                  icon={tempCopied ? <CheckOutlined /> : <CopyOutlined />}
                  onClick={() => void copyText(tempPassword, () => setTempCopied(true))}
                >
                  {tempCopied ? t('keys.copied') : t('admin.resetPw.copyTemp')}
                </Button>,
              ]
            : undefined
        }
        maskClosable={!tempPassword}
        onOk={() => void resetPassword()}
        okText={t('admin.resetPw.ok')}
        okButtonProps={{
          disabled: resetMode === 'own' && resetOwn.length < 8,
        }}
        cancelText={t('common.cancel')}
        confirmLoading={resetting}
        width="min(520px, calc(100vw - 32px))"
      >
        {tempPassword ? (
          <Space direction="vertical" style={{ width: '100%' }}>
            <NoticeText tone="success" text={t('admin.resetPw.tempAlert')} />
            <div className="wx-confidential-box">
              <div style={{ marginBottom: 8 }}>
                <RiskTag kind="confidential" />
              </div>
              <Typography.Text copyable code style={{ wordBreak: 'break-all' }}>
                {tempPassword}
              </Typography.Text>
            </div>
          </Space>
        ) : (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <Radio.Group
              value={resetMode}
              onChange={(e) => setResetMode(e.target.value as 'generate' | 'own')}
            >
              <Space direction="vertical">
                <Radio value="generate">
                  {t('admin.resetPw.modeGenerate')}
                </Radio>
                <Radio value="own">
                  {t('admin.resetPw.modeOwn')}
                </Radio>
              </Space>
            </Radio.Group>
            {resetMode === 'generate' ? (
              <Typography.Text type="secondary">{t('admin.resetPw.generateHelp')}</Typography.Text>
            ) : (
              <Field id="admin-reset-own" className="wx-confidential-field" label={<>{t('admin.resetPw.ownLabel')} <RiskTag kind="confidential" /></>}>
                <Input.Password
                  id="admin-reset-own"
                  placeholder={t('admin.resetPw.ownPlaceholder')}
                  value={resetOwn}
                  onChange={(e) => setResetOwn(e.target.value)}
                  autoComplete="new-password"
                />
              </Field>
            )}
          </Space>
        )}
      </Modal>

      <Modal
        title={
          rateTarget
            ? t('admin.rateLimit.title', { name: rateTarget.name })
            : t('admin.action.rateLimit')
        }
        open={rateTarget !== null}
        onCancel={() => setRateTarget(null)}
        onOk={() => void saveRateLimit()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        confirmLoading={rateSaving}
        width="min(520px, calc(100vw - 32px))"
      >
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <Field id="admin-rate-requests" label={t('admin.rateLimit.requestsLabel')}>
            <InputNumber
              id="admin-rate-requests"
              min={0}
              precision={0}
              placeholder={t('admin.rateLimit.defaultWord')}
              value={rateRequests}
              onChange={(v) => setRateRequests(v)}
              style={{ width: '100%' }}
            />
          </Field>
          <Field id="admin-rate-messages" label={t('admin.rateLimit.messagesLabel')}>
            <InputNumber
              id="admin-rate-messages"
              min={0}
              precision={0}
              placeholder={t('admin.rateLimit.defaultWord')}
              value={rateMessages}
              onChange={(v) => setRateMessages(v)}
              style={{ width: '100%' }}
            />
          </Field>
          <Typography.Text type="secondary">{t('admin.rateLimit.help')}</Typography.Text>
        </Space>
      </Modal>

      <Modal
        title={
          limitTarget
            ? t('admin.instanceLimit.title', { name: limitTarget.name })
            : t('admin.action.instanceLimit')
        }
        open={limitTarget !== null}
        onCancel={() => setLimitTarget(null)}
        onOk={() => void saveInstanceLimit()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        confirmLoading={limitSaving}
        width="min(520px, calc(100vw - 32px))"
      >
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <Field id="admin-instance-limit" label={t('admin.instanceLimit.label')}>
            <InputNumber
              id="admin-instance-limit"
              min={0}
              precision={0}
              placeholder={t('admin.instanceLimit.planWord')}
              value={limitValue}
              onChange={(v) => setLimitValue(v)}
              style={{ width: '100%' }}
            />
          </Field>
          <Typography.Text type="secondary">
            {t('admin.instanceLimit.help', {
              planLimit: limitTarget?.plan_instance_limit ?? limitTarget?.instance_limit ?? '',
            })}
          </Typography.Text>
        </Space>
      </Modal>

      {/* Customer ki API keys / session — suchi, ek band,
          saare band; band karne ke baad suchi taaza aati hai. */}
      <Modal
        title={
          accessTarget
            ? t(accessTarget.kind === 'keys' ? 'admin.keys.title' : 'admin.sessions.title', {
                name: accessTarget.customer.name,
              })
            : ''
        }
        open={accessTarget !== null}
        onCancel={() => setAccessTarget(null)}
        width="min(680px, calc(100vw - 32px))"
        footer={[
          <Button key="close" onClick={() => setAccessTarget(null)}>
            {t('common.close')}
          </Button>,
          <Button
            key="all"
            danger
            loading={accessBusy === 'all'}
            disabled={
              accessLoading ||
              (accessTarget?.kind === 'keys'
                ? !accessKeys.some((k) => !k.revoked_at)
                : !accessSessions.some((s) => !s.revoked_at))
            }
            onClick={revokeAccessAll}
          >
            {t(accessTarget?.kind === 'keys' ? 'admin.keys.revokeAll' : 'admin.sessions.closeAll')}
          </Button>,
        ]}
      >
        {accessLoading ? (
          <Skeleton active paragraph={{ rows: 4 }} />
        ) : accessError ? (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <NoticeText tone="error" text={accessError} />
            <Button
                  onClick={() =>
                accessTarget && void loadAccess(accessTarget.customer, accessTarget.kind)
              }
            >
              {t('common.retry')}
            </Button>
          </Space>
        ) : accessTarget?.kind === 'keys' ? (
          accessKeys.length === 0 ? (
            emptyBlock(t('admin.keys.emptyTitle'), t('admin.keys.emptyText'))
          ) : (
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              {accessKeys.map((k) => (
                <div
                  key={k.id}
                  style={{
                    borderBottom: '1px solid #e3e8ea',
                    padding: '10px 0',
                    display: 'flex',
                    flexWrap: 'wrap',
                    gap: 10,
                    alignItems: 'flex-start',
                    justifyContent: 'space-between',
                  }}
                >
                  <Space direction="vertical" size={2} style={{ minWidth: 0, flex: '1 1 220px' }}>
                    <Space size={8} wrap>
                      <Typography.Text strong>{k.name || t('admin.action.apiKeys')}</Typography.Text>
                      {k.revoked_at ? (
                        <StatusTag color="error">{t('keys.closed')}</StatusTag>
                      ) : (
                        <StatusTag color="success">{t('keys.active')}</StatusTag>
                      )}
                    </Space>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {t('keys.col.for')}:{' '}
                      {k.instance_id
                        ? (instancesAll.find((i) => i.id === k.instance_id)?.name ?? shortId(k.instance_id))
                        : t('keys.allInstances')}
                    </Typography.Text>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {t('keys.col.created')}: {formatDateTime(k.created_at)} ·{' '}
                      {t('keys.col.lastUsed')}:{' '}
                      {k.last_used_at ? formatDateTime(k.last_used_at) : t('keys.neverUsed')}
                    </Typography.Text>
                    {k.revoked_at && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('keys.closed')}: {formatDateTime(k.revoked_at)}
                      </Typography.Text>
                    )}
                  </Space>
                  {!k.revoked_at && (
                    <Button
                      size="small"
                      danger
                      loading={accessBusy === k.id}
                      onClick={() => revokeAccessOne(k.id)}
                    >
                      {t('keys.revokeBtn')}
                    </Button>
                  )}
                </div>
              ))}
            </Space>
          )
        ) : accessSessions.length === 0 ? (
          emptyBlock(t('admin.sessions.emptyTitle'), t('admin.sessions.emptyText'))
        ) : (
          <Space direction="vertical" size={10} style={{ width: '100%' }}>
            {accessSessions.map((s) => {
              const expired =
                !s.revoked_at && !!s.expires_at && new Date(s.expires_at).getTime() < Date.now();
              // Extra field (ip/device aadi) jo mile dikhao; token
              // jaisi gupt cheez kabhi nahi.
              const extras = Object.entries(s).filter(
                ([key, value]) =>
                  !['id', 'created_at', 'expires_at', 'revoked_at', 'customer_id'].includes(key) &&
                  !/token|hash|secret|password/i.test(key) &&
                  (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') &&
                  value !== '' &&
                  value !== null,
              );
              const extraLabel = (key: string) =>
                key === 'ip' || key === 'ip_address'
                  ? t('admin.sessions.ip')
                  : key === 'user_agent' || key === 'device'
                    ? t('admin.sessions.device')
                    : key === 'last_used_at'
                      ? t('keys.col.lastUsed')
                      : key.replace(/_/g, ' ').replace(/^./, (ch) => ch.toUpperCase());
              const extraValue = (key: string, value: unknown) =>
                key.endsWith('_at') && typeof value === 'string'
                  ? formatDateTime(value)
                  : String(value);
              return (
                <div
                  key={s.id}
                  style={{
                    borderBottom: '1px solid #e3e8ea',
                    padding: '10px 0',
                    display: 'flex',
                    flexWrap: 'wrap',
                    gap: 10,
                    alignItems: 'flex-start',
                    justifyContent: 'space-between',
                  }}
                >
                  <Space direction="vertical" size={2} style={{ minWidth: 0, flex: '1 1 220px' }}>
                    <Space size={8} wrap>
                      <Typography.Text strong>
                        {t('admin.action.sessions')}
                      </Typography.Text>
                      {s.revoked_at ? (
                        <StatusTag color="error">{t('admin.sessions.revoked')}</StatusTag>
                      ) : expired ? (
                        <StatusTag>{t('admin.sessions.expired')}</StatusTag>
                      ) : (
                        <StatusTag color="success">{t('admin.sessions.active')}</StatusTag>
                      )}
                    </Space>
                    {s.created_at && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('keys.col.created')}: {formatDateTime(s.created_at)}
                      </Typography.Text>
                    )}
                    {s.expires_at && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('admin.sessions.col.expires')}: {formatDateTime(s.expires_at)}
                      </Typography.Text>
                    )}
                    {s.revoked_at && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {t('admin.sessions.revoked')}: {formatDateTime(s.revoked_at)}
                      </Typography.Text>
                    )}
                    {extras.map(([key, value]) => (
                      <Typography.Text
                        key={key}
                        type="secondary"
                        style={{ fontSize: 12, wordBreak: 'break-word' }}
                      >
                        {extraLabel(key)}: {extraValue(key, value)}
                      </Typography.Text>
                    ))}
                  </Space>
                  {!s.revoked_at && !expired && (
                    <Button
                      size="small"
                      danger
                      loading={accessBusy === s.id}
                      onClick={() => revokeAccessOne(s.id)}
                    >
                      {t('admin.sessions.close')}
                    </Button>
                  )}
                </div>
              );
            })}
          </Space>
        )}
      </Modal>
    </Space>
  );
}
