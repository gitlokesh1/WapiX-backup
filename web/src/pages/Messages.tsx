import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  App,
  Button,
  Card,
  Input,
  Pagination,
  Segmented,
  Select,
  Skeleton,
  Space,
  Table,
  Typography,
} from 'antd';
import { RedoOutlined, ReloadOutlined, SearchOutlined, StopOutlined } from '@ant-design/icons';
import {
  api,
  messagesApi,
  type ApiError,
  type CustomerMessage,
  type Instance,
  type UsageCounts,
  type UsageSummary,
} from '../api';
import { serverCodeKey, serverErrorKey, useI18n, type MessageKey, type Translate } from '../i18n';
import { StatusTag, useIsPhone } from '../ui';

// Messages page — customer ka apna bheja-record aur usage ankde.
// Upar chaar avadhi ke saar-card (24 ghante / 7 din / 30 din /
// kul), neeche poori suchi status-chip, khoj aur instance
// chhantai ke saath. Ek page me 50 kataar; kul gin-ti server
// deta hai, usi se aage-peeche chalta hai.

const PAGE_SIZE = 50;

type StatusFilter = 'all' | 'queued' | 'sending' | 'sent' | 'failed' | 'cancelled';

const STATUS_OPTIONS: { value: StatusFilter; label: MessageKey }[] = [
  { value: 'all', label: 'common.all' },
  { value: 'queued', label: 'admin.msg.status.queued' },
  { value: 'sending', label: 'admin.msg.status.sending' },
  { value: 'sent', label: 'admin.msg.status.sent' },
  { value: 'failed', label: 'admin.msg.status.failed' },
  { value: 'cancelled', label: 'admin.msg.status.cancelled' },
];

function statusTag(status: string, t: Translate) {
  const map: Record<string, { color: string; label: MessageKey }> = {
    queued: { color: 'default', label: 'admin.msg.status.queued' },
    sending: { color: 'processing', label: 'admin.msg.status.sending' },
    sent: { color: 'success', label: 'admin.msg.status.sent' },
    failed: { color: 'error', label: 'admin.msg.status.failed' },
    cancelled: { color: 'warning', label: 'admin.msg.status.cancelled' },
  };
  const found = map[status];
  return <StatusTag color={found?.color}>{found ? t(found.label) : status}</StatusTag>;
}

// kind server se aata hai (text/image/…) — pehchana ho to apni
// bhasha me, warna jaisa hai waisa.
function kindLabel(kind: string, t: Translate): string {
  const known: Record<string, MessageKey> = {
    text: 'chat.type.unknown',
    image: 'chat.type.image',
    video: 'chat.type.video',
    audio: 'chat.type.audio',
    document: 'chat.type.document',
    sticker: 'chat.type.sticker',
    location: 'chat.type.location',
    contact: 'chat.type.contact',
  };
  return known[kind] ? t(known[kind]) : kind;
}

function countsLine(c: UsageCounts, t: Translate): string {
  const parts = [
    `${t('admin.msg.status.sent')} ${c.sent}`,
    `${t('admin.msg.status.failed')} ${c.failed}`,
    `${t('admin.msg.status.queued')} ${c.queued}`,
  ];
  if (c.sending > 0) parts.push(`${t('admin.msg.status.sending')} ${c.sending}`);
  if ((c.cancelled ?? 0) > 0) parts.push(`${t('admin.msg.status.cancelled')} ${c.cancelled}`);
  return parts.join(' · ');
}

export default function MessagesPage({ apiKey }: { apiKey: string }) {
  const { t, formatDateTime } = useI18n();
  const { message, modal } = App.useApp();
  const isPhone = useIsPhone();
  const [usage, setUsage] = useState<UsageSummary | null>(null);
  const [usageLoading, setUsageLoading] = useState(true);
  const [usageError, setUsageError] = useState('');
  const [instances, setInstances] = useState<Instance[]>([]);
  const [messages, setMessages] = useState<CustomerMessage[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [status, setStatus] = useState<StatusFilter>('all');
  const [instanceId, setInstanceId] = useState<string | undefined>(undefined);
  const [search, setSearch] = useState('');
  const [query, setQuery] = useState('');
  const [page, setPage] = useState(1);
  // Chal raha cancel/retry — ek samay ek hi, dohra dabav roko.
  const [actionBusyId, setActionBusyId] = useState<string | null>(null);
  // Der se aaya purana jawab nayi chhantai ko na kuchle.
  const requestSeq = useRef(0);

  const loadUsage = useCallback(async () => {
    if (!apiKey) {
      setUsageLoading(false);
      return;
    }
    setUsageLoading(true);
    try {
      setUsage(await messagesApi.usage(apiKey));
      setUsageError('');
    } catch (e) {
      setUsageError(e instanceof Error ? e.message : t('msg.usageFailed'));
    } finally {
      setUsageLoading(false);
    }
  }, [apiKey, t]);

  const loadInstances = useCallback(async () => {
    if (!apiKey) return;
    try {
      setInstances(await api.listInstances(apiKey));
    } catch {
      // Instance chhantai na mile to suchi phir bhi chalegi.
      setInstances([]);
    }
  }, [apiKey]);

  const loadMessages = useCallback(async () => {
    if (!apiKey) {
      setLoading(false);
      return;
    }
    const seq = ++requestSeq.current;
    setLoading(true);
    try {
      const data = await messagesApi.list(apiKey, {
        instance_id: instanceId,
        status: status === 'all' ? undefined : status,
        q: query || undefined,
        limit: PAGE_SIZE,
        offset: (page - 1) * PAGE_SIZE,
      });
      if (seq !== requestSeq.current) return;
      setMessages(data.messages ?? []);
      setTotal(data.total ?? 0);
      setError('');
    } catch (e) {
      if (seq !== requestSeq.current) return;
      setError(e instanceof Error ? e.message : t('msg.loadFailed'));
    } finally {
      if (seq === requestSeq.current) setLoading(false);
    }
  }, [apiKey, instanceId, status, query, page, t]);

  useEffect(() => {
    void loadUsage();
    void loadInstances();
  }, [loadUsage, loadInstances]);

  useEffect(() => {
    void loadMessages();
  }, [loadMessages]);

  // Khoj likhte hi turant nahi — thoda ruk kar, taaki har akshar
  // par server ko na bulana pade.
  useEffect(() => {
    const id = window.setTimeout(() => {
      setQuery(search.trim());
      setPage(1);
    }, 400);
    return () => window.clearTimeout(id);
  }, [search]);

  const refreshAll = () => {
    void loadUsage();
    void loadInstances();
    void loadMessages();
  };

  // Galti ka sandesh chuni bhasha me — pehchan server ke code
  // se (409 ke code i18n me anuvaadit hain), warna server ka
  // apna sandesh (wo bhi Accept-Language se usi bhasha me aata
  // hai), warna apna aam sandesh.
  const actionError = (e: unknown, fallback: MessageKey) => {
    const codeKey =
      serverCodeKey((e as ApiError)?.code) ??
      (e instanceof Error ? serverErrorKey(e.message) : null);
    if (codeKey) return t(codeKey);
    return e instanceof Error && e.message ? e.message : t(fallback);
  };

  const doCancel = async (m: CustomerMessage) => {
    setActionBusyId(m.id);
    try {
      await messagesApi.cancel(apiKey, m.id);
      message.success(t('msg.cancelledDone'));
      void loadMessages();
      void loadUsage();
    } catch (e) {
      message.error(actionError(e, 'msg.cancelFailed'));
      // Sthiti badal chuki ho sakti hai (jaise bhej diya gaya) —
      // suchi taaza karke asal sthiti dikhao.
      void loadMessages();
    } finally {
      setActionBusyId(null);
    }
  };

  const confirmCancel = (m: CustomerMessage) => {
    modal.confirm({
      title: t('msg.cancelConfirmTitle'),
      content: t('msg.cancelConfirmText', { to: m.to || '—' }),
      okText: t('msg.cancelConfirmOk'),
      okButtonProps: { danger: true },
      cancelText: t('common.no'),
      onOk: () => void doCancel(m),
    });
  };

  const doRetry = async (m: CustomerMessage) => {
    setActionBusyId(m.id);
    try {
      await messagesApi.retry(apiKey, m.id);
      message.success(t('msg.retryDone'));
      void loadMessages();
      void loadUsage();
    } catch (e) {
      message.error(actionError(e, 'msg.retryFailed'));
      void loadMessages();
    } finally {
      setActionBusyId(null);
    }
  };

  // Sthiti-anusaar button — queued par radd, failed/cancelled
  // par dobara bhejo; baaki sthiti par kuchh nahi.
  const actionButton = (m: CustomerMessage) => {
    if (m.status === 'queued') {
      return (
        <Button
          size="small"
          danger
          icon={<StopOutlined />}
          loading={actionBusyId === m.id}
          disabled={actionBusyId !== null && actionBusyId !== m.id}
          onClick={() => confirmCancel(m)}
        >
          {t('msg.action.cancel')}
        </Button>
      );
    }
    if (m.status === 'failed' || m.status === 'cancelled') {
      return (
        <Button
          size="small"
          icon={<RedoOutlined />}
          loading={actionBusyId === m.id}
          disabled={actionBusyId !== null && actionBusyId !== m.id}
          onClick={() => void doRetry(m)}
        >
          {t('msg.action.retry')}
        </Button>
      );
    }
    return null;
  };

  const periods: { label: MessageKey; counts?: UsageCounts }[] = [
    { label: 'msg.period.24h', counts: usage?.last_24h },
    { label: 'msg.period.7d', counts: usage?.last_7_days },
    { label: 'msg.period.30d', counts: usage?.last_30_days },
    { label: 'msg.period.allTime', counts: usage?.all_time },
  ];

  const emptyNode = (
    <div className="wx-empty">
      <div className="wx-empty-title">{t('msg.emptyTitle')}</div>
      <p className="wx-empty-text">{t('msg.emptyText')}</p>
      {(status !== 'all' || instanceId || search.trim()) && (
        <Button
          onClick={() => {
            setStatus('all');
            setInstanceId(undefined);
            setSearch('');
            setPage(1);
          }}
        >
          {t('msg.clearFilters')}
        </Button>
      )}
    </div>
  );

  const pagination = (
    <Pagination
      current={page}
      pageSize={PAGE_SIZE}
      total={total}
      hideOnSinglePage
      showSizeChanger={false}
      onChange={setPage}
      style={{ textAlign: 'center', marginTop: 12 }}
    />
  );

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card
        title={t('msg.usageTitle')}
        extra={
          <Button icon={<ReloadOutlined />} onClick={refreshAll} loading={loading || usageLoading}>
            {t('common.refresh')}
          </Button>
        }
      >
        {usageLoading && !usage ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : usageError && !usage ? (
          <div className="wx-empty">
                  <div className="wx-empty-title">{t('msg.usageFailed')}</div>
            <p className="wx-empty-text">{usageError}</p>
            <Button icon={<ReloadOutlined />} onClick={() => void loadUsage()}>
              {t('common.retry')}
            </Button>
          </div>
        ) : (
          <>
            {usageError && (
              <Alert type="error" showIcon message={usageError} style={{ marginBottom: 12 }} />
            )}
            {/* Ankde saada panktiyon me — chaar stat dabbe nahi. */}
            <Space direction="vertical" size={6} style={{ width: '100%' }}>
              {periods.map((p) => (
                <div
                  key={p.label}
                  style={{ display: 'flex', flexWrap: 'wrap', gap: '2px 14px', alignItems: 'baseline' }}
                >
                  <span style={{ minWidth: 150, fontWeight: 600 }}>{t(p.label)}</span>
                  <span>
                    <strong style={{ fontSize: 17 }}>{p.counts?.total ?? '—'}</strong>{' '}
                    <Typography.Text type="secondary">{t('msg.total')}</Typography.Text>
                  </span>
                  {p.counts && (
                    <Typography.Text type="secondary">{countsLine(p.counts, t)}</Typography.Text>
                  )}
                </div>
              ))}
            </Space>
            {usage && usage.instances.length > 0 && (
              <div style={{ marginTop: 16 }}>
                <Typography.Text strong>{t('msg.byInstance')}</Typography.Text>
                <Space direction="vertical" size={4} style={{ width: '100%', marginTop: 8 }}>
                  {usage.instances.map((row) => (
                    <div
                      key={row.instance_id}
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        flexWrap: 'wrap',
                        gap: 8,
                      }}
                    >
                      <Typography.Text>{row.instance_name || '—'}</Typography.Text>
                      <Typography.Text type="secondary">
                        {row.last_30_days.total} {t('msg.total')} ·{' '}
                        {countsLine(row.last_30_days, t)}
                      </Typography.Text>
                    </div>
                  ))}
                </Space>
              </div>
            )}
          </>
        )}
      </Card>

      <Card title={t('msg.logTitle')}>
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            gap: 10,
            alignItems: 'center',
            marginBottom: 14,
            width: '100%',
          }}
        >
          {/* Phone par status filter card se bahar nikal jata tha
              (498px chauda) — apne dabbe me side-scroll hoga,
              page kabhi chauda nahi hoga. */}
          <div
            style={{
              maxWidth: '100%',
              minWidth: 0,
              overflowX: 'auto',
              scrollbarWidth: 'none',
            }}
          >
          <Segmented<StatusFilter>
            aria-label={t('common.status')}
            value={status}
            onChange={(v) => {
              setStatus(v);
              setPage(1);
            }}
            options={STATUS_OPTIONS.map((o) => ({ value: o.value, label: t(o.label) }))}
          />
          </div>
          <Select
            aria-label={t('common.instance')}
            placeholder={t('msg.allInstances')}
            value={instanceId}
            allowClear
            onChange={(v) => {
              setInstanceId(v);
              setPage(1);
            }}
            style={{ minWidth: isPhone ? 160 : 200 }}
            options={instances.map((i) => ({
              value: i.id,
              label: i.phone ? `${i.name} (${i.phone})` : i.name,
            }))}
          />
          <Input
            allowClear
            prefix={<SearchOutlined style={{ color: '#8fa9ae' }} />}
            aria-label={t('msg.searchPlaceholder')}
            placeholder={t('msg.searchPlaceholder')}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            style={{ width: isPhone ? 170 : 220 }}
          />
        </div>
        {error && <Alert type="error" showIcon message={error} style={{ marginBottom: 12 }} />}
        {isPhone ? (
          loading && messages.length === 0 ? (
            <Skeleton active paragraph={{ rows: 4 }} />
          ) : messages.length ? (
            <>
              {messages.map((m) => (
                <div key={m.id} style={{ padding: '12px 0', borderTop: '1px solid #e7edef' }}>
                  <Space direction="vertical" size={4} style={{ width: '100%' }}>
                    <Space wrap>
                      <Typography.Text strong>{m.to || '—'}</Typography.Text>
                      {statusTag(m.status, t)}
                      <Typography.Text type="secondary">{kindLabel(m.kind, t)}</Typography.Text>
                    </Space>
                    <Typography.Text type="secondary">
                      {m.instance_name || '—'}
                    </Typography.Text>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {formatDateTime(m.created_at)}
                      {m.sent_at
                        ? ` · ${t('admin.msg.col.sentAt')}: ${formatDateTime(m.sent_at)}`
                        : ''}
                    </Typography.Text>
                    {m.error && <Typography.Text type="danger">{m.error}</Typography.Text>}
                    {actionButton(m) && <Space wrap>{actionButton(m)}</Space>}
                  </Space>
                </div>
              ))}
              {pagination}
            </>
          ) : error ? (
            <div className="wx-empty">
              <Button icon={<ReloadOutlined />} onClick={() => void loadMessages()}>
                {t('common.retry')}
              </Button>
            </div>
          ) : (
            emptyNode
          )
        ) : (
          <>
            <Table<CustomerMessage>
              rowKey="id"
              loading={loading}
              scroll={{ x: 1030 }}
              dataSource={messages}
              pagination={false}
              locale={{ emptyText: emptyNode }}
              columns={[
                {
                  title: t('admin.msg.col.to'),
                  width: 170,
                  render: (_, m) => <Typography.Text strong>{m.to || '—'}</Typography.Text>,
                },
                { title: t('common.instance'), width: 170, render: (_, m) => m.instance_name || '—' },
                {
                  title: t('admin.msg.col.kind'),
                  width: 110,
                  render: (_, m) => kindLabel(m.kind, t),
                },
                { title: t('common.status'), width: 130, render: (_, m) => statusTag(m.status, t) },
                {
                  title: t('admin.msg.col.error'),
                  render: (_, m) =>
                    m.error ? (
                      <Typography.Text type="danger">{m.error}</Typography.Text>
                    ) : (
                      <Typography.Text type="secondary">—</Typography.Text>
                    ),
                },
                {
                  title: t('admin.msg.col.time'),
                  width: 170,
                  render: (_, m) => formatDateTime(m.created_at),
                },
                {
                  title: t('admin.msg.col.sentAt'),
                  width: 170,
                  render: (_, m) =>
                    m.sent_at ? formatDateTime(m.sent_at) : <Typography.Text type="secondary">—</Typography.Text>,
                },
                {
                  title: t('common.action'),
                  width: 130,
                  render: (_, m) =>
                    actionButton(m) ?? <Typography.Text type="secondary">—</Typography.Text>,
                },
              ]}
            />
            {pagination}
          </>
        )}
      </Card>
    </Space>
  );
}
