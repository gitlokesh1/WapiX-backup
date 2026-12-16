import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  App,
  Button,
  Card,
  Collapse,
  Input,
  Modal,
  Pagination,
  Popconfirm,
  Select,
  Skeleton,
  Space,
  Table,
  Typography,
} from 'antd';
import { RedoOutlined, ReloadOutlined, SendOutlined } from '@ant-design/icons';
import { api, webhooksApi, type ApiError, type Instance, type WebhookDelivery, type WebhookInfo } from '../api';
import { serverCodeKey, serverErrorKey, useI18n, type MessageKey } from '../i18n';
import { Field, RiskTag, StatusTag, TABLE_PAGINATION, useIsPhone } from '../ui';

// Webhooks page — har instance ka webhook URL set/test karo.
// Event aane par WapiX customer ke URL par POST bhejta hai;
// secret diya ho to HMAC-SHA256 signature header aata hai.
// (docs/architecture.md, Section 4.2)

const EVENTS: { name: string; matlab: MessageKey }[] = [
  { name: 'instance.connected', matlab: 'wh.event.connected' },
  { name: 'instance.disconnected', matlab: 'wh.event.disconnected' },
  { name: 'instance.restricted', matlab: 'wh.event.restricted' },
  { name: 'instance.logged_out', matlab: 'wh.event.loggedOut' },
  { name: 'instance.pair_success', matlab: 'wh.event.pairSuccess' },
  { name: 'instance.link_failed', matlab: 'wh.event.linkFailed' },
  { name: 'instance.stream_replaced', matlab: 'wh.event.streamReplaced' },
  { name: 'message.received', matlab: 'wh.event.received' },
  { name: 'message.sent', matlab: 'wh.event.sent' },
  { name: 'message.failed', matlab: 'wh.event.failed' },
  { name: 'webhook.test', matlab: 'wh.event.test' },
];

const DELIVERY_PAGE_SIZE = 20;

type DeliveryStatusFilter = 'all' | 'delivered' | 'failed' | 'pending' | 'dropped';

const DELIVERY_STATUS_OPTIONS: { value: DeliveryStatusFilter; label: MessageKey }[] = [
  { value: 'all', label: 'wh.del.allStatuses' },
  { value: 'delivered', label: 'admin.whDel.status.delivered' },
  { value: 'failed', label: 'admin.whDel.status.failed' },
  { value: 'pending', label: 'admin.whDel.status.pending' },
  { value: 'dropped', label: 'admin.whDel.status.dropped' },
];

// Delivery sthiti tag — admin wale rang/label hi, taaki ek hi
// sthiti do jagah do roop me na dikhe. Dropped = queue bharne
// par gira event (server use alag status deta hai).
function deliveryStatusTag(status: string, t: (key: MessageKey) => string) {
  const st = status.toLowerCase();
  const map: Record<string, { color: string; label: MessageKey }> = {
    dropped: { color: 'volcano', label: 'admin.whDel.status.dropped' },
    failed: { color: 'error', label: 'admin.whDel.status.failed' },
    error: { color: 'error', label: 'admin.whDel.status.failed' },
    dead: { color: 'error', label: 'admin.whDel.status.failed' },
    delivered: { color: 'success', label: 'admin.whDel.status.delivered' },
    success: { color: 'success', label: 'admin.whDel.status.delivered' },
    sent: { color: 'success', label: 'admin.whDel.status.delivered' },
    ok: { color: 'success', label: 'admin.whDel.status.delivered' },
    pending: { color: 'gold', label: 'admin.whDel.status.pending' },
    queued: { color: 'gold', label: 'admin.whDel.status.pending' },
    retrying: { color: 'gold', label: 'admin.whDel.status.pending' },
    sending: { color: 'gold', label: 'admin.whDel.status.pending' },
  };
  const found = map[st];
  return <StatusTag color={found?.color}>{found ? t(found.label) : status}</StatusTag>;
}

export default function WebhooksPage({ apiKey }: { apiKey: string }) {
  const { t, formatDateTime } = useI18n();
  const { message } = App.useApp();
  const isPhone = useIsPhone();
  const [instances, setInstances] = useState<Instance[]>([]);
  const [selected, setSelected] = useState<string | undefined>(undefined);
  const [info, setInfo] = useState<WebhookInfo | null>(null);
  const [url, setUrl] = useState('');
  const [secret, setSecret] = useState('');
  const [loading, setLoading] = useState(false);
  const [instancesLoading, setInstancesLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  // Delivery history — upar chune instance ki hi.
  const [deliveries, setDeliveries] = useState<WebhookDelivery[]>([]);
  const [deliveryTotal, setDeliveryTotal] = useState(0);
  const [deliveryStatus, setDeliveryStatus] = useState<DeliveryStatusFilter>('all');
  const [deliveryPage, setDeliveryPage] = useState(1);
  const [deliveriesLoading, setDeliveriesLoading] = useState(false);
  const [deliveryError, setDeliveryError] = useState('');
  // Chal raha replay — ek samay ek hi, dohra dabav roko.
  const [replayingId, setReplayingId] = useState<string | null>(null);
  const deliverySeq = useRef(0);

  const loadInstances = useCallback(async () => {
    if (!apiKey) {
      setInstancesLoading(false);
      return;
    }
    setInstancesLoading(true);
    try {
      const insts = await api.listInstances(apiKey);
      setInstances(insts);
      setSelected((prev) => prev ?? insts[0]?.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : t('wh.instancesFailed'));
    } finally {
      setInstancesLoading(false);
    }
  }, [apiKey, t]);

  const loadWebhook = useCallback(async () => {
    if (!apiKey || !selected) return;
    setLoading(true);
    setError('');
    try {
      const wh = await webhooksApi.get(apiKey, selected);
      setInfo(wh);
      setUrl(wh.url);
      setSecret('');
    } catch (e) {
      setError(e instanceof Error ? e.message : t('wh.loadFailed'));
    } finally {
      setLoading(false);
    }
  }, [apiKey, selected, t]);

  useEffect(() => {
    void loadInstances();
  }, [loadInstances]);

  useEffect(() => {
    void loadWebhook();
  }, [loadWebhook]);

  const loadDeliveries = useCallback(async () => {
    if (!apiKey || !selected) {
      setDeliveries([]);
      setDeliveryTotal(0);
      return;
    }
    const seq = ++deliverySeq.current;
    setDeliveriesLoading(true);
    try {
      const data = await webhooksApi.deliveries(apiKey, selected, {
        status: deliveryStatus === 'all' ? undefined : deliveryStatus,
        limit: DELIVERY_PAGE_SIZE,
        offset: (deliveryPage - 1) * DELIVERY_PAGE_SIZE,
      });
      if (seq !== deliverySeq.current) return;
      setDeliveries(data.deliveries ?? []);
      setDeliveryTotal(data.total ?? 0);
      setDeliveryError('');
    } catch (e) {
      if (seq !== deliverySeq.current) return;
      setDeliveryError(e instanceof Error ? e.message : t('wh.del.loadFailed'));
    } finally {
      if (seq === deliverySeq.current) setDeliveriesLoading(false);
    }
  }, [apiKey, selected, deliveryStatus, deliveryPage, t]);

  useEffect(() => {
    void loadDeliveries();
  }, [loadDeliveries]);

  const doSave = async () => {
    if (!selected) return;
    setSaving(true);
    try {
      // Khaali secret saaf taur par bheja jata hai (chetaavni ke
      // baad hi yahan aate hain) — uska matlab secret hatana hai.
      // PUT ka jawab has_secret ke saath asal sthiti deta hai.
      const wh = await webhooksApi.set(apiKey, selected, url.trim(), secret.trim());
      setSecret('');
      setInfo(wh);
      setUrl(wh.url);
      message.success(t('wh.saved'));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('wh.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  // Secret hatana alag saaf action hai — URL waisa hi rehta hai.
  const doRemoveSecret = async () => {
    if (!selected || !info) return;
    setSaving(true);
    try {
      const wh = await webhooksApi.set(apiKey, selected, info.url, '');
      setSecret('');
      setInfo(wh);
      setUrl(wh.url);
      message.success(t('wh.secretRemoved'));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('wh.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const onSaveClick = () => {
    // Backend par khaali secret = secret hatana. Laga hua secret
    // chup-chaap na mite — pehle saaf chetaavni.
    if (info?.has_secret && !secret.trim()) {
      Modal.confirm({
        title: t('wh.secretWillClearTitle'),
        content: t('wh.secretWillClearText'),
        okText: t('wh.saveAnyway'),
        okButtonProps: { danger: true },
        cancelText: t('common.cancel'),
        onOk: () => void doSave(),
      });
      return;
    }
    void doSave();
  };

  const doTest = async () => {
    if (!selected) return;
    try {
      await webhooksApi.test(apiKey, selected);
      message.success(t('wh.testSent'));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('wh.testFailed'));
    }
  };

  const doRemove = async () => {
    if (!selected) return;
    try {
      const wh = await webhooksApi.remove(apiKey, selected);
      setInfo(wh);
      setUrl('');
      setSecret('');
      message.success(t('wh.removed'));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('wh.removeFailed'));
    }
  };

  // Asafal/giri delivery dobara bhejo — pushti nahi,
  // seedha; wajah server ke code se chuni bhasha me (409 ke
  // code i18n me anuvaadit hain), ek-instance wali key par
  // 403 ki alag saaf wajah.
  const doReplay = async (d: WebhookDelivery) => {
    if (!selected) return;
    setReplayingId(d.id);
    try {
      await webhooksApi.replayDelivery(apiKey, selected, d.id);
      message.success(t('wh.del.replayDone'));
      void loadDeliveries();
    } catch (e) {
      const codeKey =
        serverCodeKey((e as ApiError)?.code) ??
        (e instanceof Error ? serverErrorKey(e.message) : null);
      if (codeKey) {
        message.error(t(codeKey));
      } else if ((e as ApiError)?.status === 403) {
        message.error(t('err.replayScopedKey'));
      } else {
        message.error(e instanceof Error && e.message ? e.message : t('wh.del.replayFailed'));
      }
      // Sthiti badal chuki ho sakti hai — suchi taaza karo.
      void loadDeliveries();
    } finally {
      setReplayingId(null);
    }
  };

  // Replay button sirf failed/dropped par; baaki par kuchh nahi.
  const replayButton = (d: WebhookDelivery) => {
    const st = d.status.toLowerCase();
    if (st !== 'failed' && st !== 'dropped') return null;
    return (
      <Button
        size="small"
        icon={<RedoOutlined />}
        loading={replayingId === d.id}
        disabled={replayingId !== null && replayingId !== d.id}
        onClick={() => void doReplay(d)}
      >
        {t('wh.del.replayBtn')}
      </Button>
    );
  };

  // Bina save kiye badlav — test purane URL par jayega, isliye
  // test tab tak band hai jab tak save na ho.
  const dirty = !!info && (url.trim() !== info.url || secret.trim() !== '');

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <Card
      title={t('wh.settingTitle')}
        extra={
          <Button icon={<ReloadOutlined />} onClick={() => { void loadInstances(); void loadWebhook(); void loadDeliveries(); }}>
            {t('common.refresh')}
          </Button>
        }
      >
        <p style={{ margin: '0 0 14px', fontSize: 13.5, lineHeight: 1.6, color: '#42565e', maxWidth: 640 }}>
          {t('wh.intro')}
        </p>
        {instancesLoading && instances.length === 0 ? (
          <Skeleton active paragraph={{ rows: 4 }} />
        ) : instances.length === 0 ? (
          error ? (
            <div className="wx-empty">
              <div className="wx-empty-title">{t('wh.instancesFailed')}</div>
              <p className="wx-empty-text">{error}</p>
              <Button icon={<ReloadOutlined />} onClick={() => void loadInstances()}>
                {t('common.retry')}
              </Button>
            </div>
          ) : (
            <div className="wx-empty">
              <div className="wx-empty-title">{t('wh.emptyTitle')}</div>
              <p className="wx-empty-text">{t('wh.emptyText')}</p>
            </div>
          )
        ) : loading && !info ? (
          <Skeleton active paragraph={{ rows: 4 }} />
        ) : (
          <>
            {error && <Alert type="error" showIcon message={error} style={{ marginBottom: 12 }} />}
            <Space direction="vertical" size={14} style={{ width: '100%' }}>
              <Field id="wh-instance" label={t('wh.instanceLabel')}>
              <Select
                id="wh-instance"
                value={selected}
                onChange={(v) => {
                  setSelected(v);
                  setDeliveryPage(1);
                }}
                style={{ width: isPhone ? '100%' : 360 }}
                options={instances.map((i) => ({
                  value: i.id,
                  label: i.phone ? `${i.name} (${i.phone})` : i.name,
                }))}
              />
              </Field>
              <Space wrap>
                <Typography.Text strong>{t('wh.statusLabel')}</Typography.Text>
                {info?.status === 'set' ? (
                  <StatusTag color="success">{t('wh.set')}</StatusTag>
                ) : (
                  <StatusTag>{t('wh.notSet')}</StatusTag>
                )}
                {info?.has_secret && <RiskTag kind="confidential" />}
              </Space>
              <Field id="wh-url" label={t('wh.urlLabel')}>
                <Input
                  id="wh-url"
                  inputMode="url"
                  placeholder="https://your-server.example.com/wapix-webhook"
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                />
              </Field>
              <Field id="wh-secret" className="wx-confidential-field" label={<>{t('wh.secretLabel')} <RiskTag kind="confidential" /></>}>
                <Input.Password
                  id="wh-secret"
                  placeholder={
                    info?.has_secret ? t('wh.secretPlaceholderKeep') : t('wh.secretPlaceholder')
                  }
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                  autoComplete="off"
                />
              </Field>
              {dirty && info?.status === 'set' && (
                <Alert type="info" showIcon message={t('wh.unsavedHint')} />
              )}
              <Space wrap>
                <Button type="primary" loading={saving} disabled={!url.trim()} onClick={onSaveClick}>
                  {t('wh.saveBtn')}
                </Button>
                <Button
                  icon={<SendOutlined />}
                  disabled={info?.status !== 'set' || dirty}
                  onClick={() => void doTest()}
                >
                  {t('wh.testBtn')}
                </Button>
                {info?.has_secret && (
                  <Popconfirm
                    title={t('wh.removeSecretTitle')}
                    description={t('wh.removeSecretDesc')}
                    okText={t('wh.removeSecretOk')}
                    okButtonProps={{ danger: true }}
                    cancelText={t('common.cancel')}
                    onConfirm={() => void doRemoveSecret()}
                  >
                    <Button danger loading={saving}>
                      {t('wh.removeSecretBtn')}
                    </Button>
                  </Popconfirm>
                )}
                {info?.status === 'set' && (
                  <Popconfirm
                    title={t('wh.removeConfirmTitle')}
                    description={t('wh.removeConfirmDesc')}
                    okText={t('wh.removeOk')}
                    okButtonProps={{ danger: true }}
                    cancelText={t('common.cancel')}
                    onConfirm={() => void doRemove()}
                  >
                    <Button danger>{t('wh.removeBtn')}</Button>
                  </Popconfirm>
                )}
              </Space>
            </Space>
          </>
        )}
      </Card>

      <Card title={t('wh.del.title')}>
        <Space wrap size={10} style={{ marginBottom: 14 }}>
          <Select<DeliveryStatusFilter>
            aria-label={t('wh.del.filterLabel')}
            value={deliveryStatus}
            onChange={(v) => {
              setDeliveryStatus(v);
              setDeliveryPage(1);
            }}
            style={{ minWidth: isPhone ? 190 : 220 }}
            options={DELIVERY_STATUS_OPTIONS.map((o) => ({
              value: o.value,
              label: t(o.label),
            }))}
          />
        </Space>
        {deliveryError && (
          <Alert type="error" showIcon message={deliveryError} style={{ marginBottom: 12 }} />
        )}
        {!selected || (deliveriesLoading && deliveries.length === 0) ? (
          instancesLoading || deliveriesLoading ? (
            <Skeleton active paragraph={{ rows: 3 }} />
          ) : (
            <div className="wx-empty">
              <div className="wx-empty-title">{t('wh.del.emptyTitle')}</div>
              <p className="wx-empty-text">{t('wh.del.emptyText')}</p>
            </div>
          )
        ) : isPhone ? (
          deliveries.length ? (
            <>
              {deliveries.map((d) => (
                <div key={d.id} style={{ padding: '12px 0', borderTop: '1px solid #e7edef' }}>
                  <Space direction="vertical" size={4} style={{ width: '100%' }}>
                    <Space wrap>
                      <Typography.Text code>{d.event}</Typography.Text>
                      {deliveryStatusTag(d.status, t)}
                    </Space>
                    <Typography.Text type="secondary" style={{ fontSize: 12, wordBreak: 'break-all' }}>
                      {d.url}
                    </Typography.Text>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {t('admin.whDel.col.attempts')}: {d.attempts} ·{' '}
                      {formatDateTime(d.updated_at || d.created_at)}
                    </Typography.Text>
                    {d.last_error && (
                      <Typography.Text type="danger">{d.last_error}</Typography.Text>
                    )}
                    {replayButton(d) && <Space wrap>{replayButton(d)}</Space>}
                  </Space>
                </div>
              ))}
              <Pagination
                current={deliveryPage}
                pageSize={DELIVERY_PAGE_SIZE}
                total={deliveryTotal}
                hideOnSinglePage
                showSizeChanger={false}
                onChange={setDeliveryPage}
                style={{ textAlign: 'center' }}
              />
            </>
          ) : deliveryError ? (
            <div className="wx-empty">
              <Button icon={<ReloadOutlined />} onClick={() => void loadDeliveries()}>
                {t('common.retry')}
              </Button>
            </div>
          ) : (
            <div className="wx-empty">
              <div className="wx-empty-title">{t('wh.del.emptyTitle')}</div>
              <p className="wx-empty-text">{t('wh.del.emptyText')}</p>
            </div>
          )
        ) : (
          <>
            <Table<WebhookDelivery>
              rowKey="id"
              loading={deliveriesLoading}
              scroll={{ x: 1030 }}
              dataSource={deliveries}
              pagination={false}
              locale={{
                emptyText: (
                  <div className="wx-empty">
                          <div className="wx-empty-title">{t('wh.del.emptyTitle')}</div>
                    <p className="wx-empty-text">{t('wh.del.emptyText')}</p>
                  </div>
                ),
              }}
              columns={[
                {
                  title: t('wh.col.event'),
                  width: 220,
                  render: (_, d) => <Typography.Text code>{d.event}</Typography.Text>,
                },
                { title: t('common.status'), width: 170, render: (_, d) => deliveryStatusTag(d.status, t) },
                {
                  title: t('admin.whDel.col.attempts'),
                  width: 100,
                  dataIndex: 'attempts',
                },
                {
                  title: t('admin.whDel.col.url'),
                  width: 220,
                  render: (_, d) => (
                    <Typography.Text ellipsis={{ tooltip: d.url }} style={{ maxWidth: 210 }}>
                      {d.url}
                    </Typography.Text>
                  ),
                },
                {
                  title: t('admin.whDel.col.error'),
                  render: (_, d) =>
                    d.last_error ? (
                      <Typography.Text type="danger">{d.last_error}</Typography.Text>
                    ) : (
                      <Typography.Text type="secondary">—</Typography.Text>
                    ),
                },
                {
                  title: t('admin.whDel.col.time'),
                  width: 170,
                  render: (_, d) => formatDateTime(d.updated_at || d.created_at),
                },
                {
                  title: t('common.action'),
                  width: 140,
                  render: (_, d) =>
                    replayButton(d) ?? <Typography.Text type="secondary">—</Typography.Text>,
                },
              ]}
            />
            <Pagination
              current={deliveryPage}
              pageSize={DELIVERY_PAGE_SIZE}
              total={deliveryTotal}
              hideOnSinglePage
              showSizeChanger={false}
              onChange={setDeliveryPage}
              style={{ textAlign: 'center', marginTop: 12 }}
            />
          </>
        )}
      </Card>

      <Collapse
        className="wx-collapse"
        items={[
          {
            key: 'events',
            label: (
              <span className="sf-collapse-label">
                {t('wh.eventsTitle')}
                <Typography.Text type="secondary" style={{ fontSize: 13 }}>
                  ({EVENTS.length})
                </Typography.Text>
              </span>
            ),
            children: (
              <>
        {isPhone ? (
          EVENTS.map((ev) => (
            <div key={ev.name} style={{ padding: '10px 0', borderTop: '1px solid #e7edef' }}>
              <Space direction="vertical" size={2}>
                <Typography.Text code>{ev.name}</Typography.Text>
                <Typography.Text type="secondary">{t(ev.matlab)}</Typography.Text>
              </Space>
            </div>
          ))
        ) : (
          <Table
            rowKey="name"
            dataSource={EVENTS}
            pagination={TABLE_PAGINATION}
            columns={[
              {
                title: t('wh.col.event'),
                width: 280,
                render: (_, ev) => <Typography.Text code>{ev.name}</Typography.Text>,
              },
              { title: t('wh.col.meaning'), render: (_, ev) => t(ev.matlab) },
            ]}
          />
        )}
                    </>
            ),
          },
        ]}
      />
    </Space>
  );
}
