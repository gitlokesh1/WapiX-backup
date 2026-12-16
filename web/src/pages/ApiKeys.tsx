import { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  App,
  Button,
  Card,
  Input,
  Modal,
  Popconfirm,
  Select,
  Space,
  Skeleton,
  Table,
  Typography,
} from 'antd';
import { CheckOutlined, CopyOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { api, keysApi, type ApiKeyRecord, type Instance } from '../api';
import { useI18n } from '../i18n';
import { Field, RiskTag, StatusTag, TABLE_PAGINATION, useIsPhone } from '../ui';

// API Keys page — customer apni key bana, dekh (masked prefix) aur
// band (revoke) kar sakta hai. Poori key sirf banne par ek baar
// dikhti hai; DB me sirf hash rehta hai. (docs/architecture.md 4.3)

export default function ApiKeysPage({ apiKey }: { apiKey: string }) {
  const { t, formatDateTime } = useI18n();
  const { message } = App.useApp();
  const isPhone = useIsPhone();
  const [keys, setKeys] = useState<ApiKeyRecord[]>([]);
  const [instances, setInstances] = useState<Instance[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState('');
  const [createInstance, setCreateInstance] = useState<string | undefined>(undefined);
  const [creating, setCreating] = useState(false);
  const [newKey, setNewKey] = useState<string>('');
  const [keyCopied, setKeyCopied] = useState(false);

  const load = useCallback(async () => {
    if (!apiKey) return;
    setLoading(true);
    setError('');
    try {
      const [ks, insts] = await Promise.all([keysApi.list(apiKey), api.listInstances(apiKey)]);
      setKeys(ks);
      setInstances(insts);
    } catch (e) {
      setError(e instanceof Error ? e.message : t('keys.listFailed'));
    } finally {
      setLoading(false);
    }
  }, [apiKey, t]);

  useEffect(() => {
    void load();
  }, [load]);

  const instanceName = (id: string | null) =>
    id ? (instances.find((i) => i.id === id)?.name ?? t('common.instance')) : t('keys.allInstances');

  const doCreate = async () => {
    setCreating(true);
    try {
      const rec = await keysApi.create(apiKey, createName.trim() || 'API key', createInstance);
      setNewKey(rec.key ?? '');
      setKeyCopied(false);
      setCreateOpen(false);
      setCreateName('');
      setCreateInstance(undefined);
      await load();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('keys.createFailed'));
    } finally {
      setCreating(false);
    }
  };

  const doRevoke = async (rec: ApiKeyRecord) => {
    try {
      await keysApi.revoke(apiKey, rec.id);
      message.success(t('keys.revoked'));
      await load();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('keys.revokeFailed'));
    }
  };

  const copyText = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setKeyCopied(true);
      message.success(t('keys.copied'));
    } catch {
      message.warning(t('keys.copyFailed'));
    }
  };

  // Nayi key bina copy kiye band karna = key hamesha ke liye gayi.
  const closeNewKey = () => {
    if (keyCopied) {
      setNewKey('');
      return;
    }
    Modal.confirm({
      title: t('keys.closeWithoutCopyTitle'),
      content: t('keys.closeWithoutCopyText'),
      okText: t('keys.closeAnyway'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => setNewKey(''),
    });
  };

  const actions = (rec: ApiKeyRecord) =>
    rec.revoked_at ? null : (
      <Popconfirm
        title={t('keys.revokeConfirmTitle')}
        description={t('keys.revokeConfirmDesc')}
        okText={t('keys.revokeOk')}
        okButtonProps={{ danger: true }}
        cancelText={t('common.no')}
        onConfirm={() => void doRevoke(rec)}
      >
        <Button danger size="small">
          {t('keys.revokeBtn')}
        </Button>
      </Popconfirm>
    );

  return (
    <Card
      title={t('keys.title')}
      extra={
        <Space wrap>
          <Button icon={<ReloadOutlined />} onClick={() => void load()}>
            {t('common.refresh')}
          </Button>
          {keys.length > 0 && (
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>
              {t('keys.newKey')}
            </Button>
          )}
        </Space>
      }
    >
      {/* Ek saada pankti — poori key ek baar, leak ho to revoke.
          Yahi baat shirshak/kadam/khaali-sthiti me teen baar nahi. */}
      <p style={{ margin: '0 0 14px', fontSize: 13.5, lineHeight: 1.6, color: '#42565e', maxWidth: 640 }}>
        {t('keys.intro')}
      </p>
      {error && keys.length > 0 && (
        <Alert type="error" showIcon message={error} style={{ marginBottom: 12 }} />
      )}
      {loading && keys.length === 0 ? (
        <Skeleton active paragraph={{ rows: 3 }} />
      ) : error && keys.length === 0 ? (
        // Load fail hua hai — ye "koi key nahi hai" wali khaali
        // sthiti nahi hai.
        <div className="wx-empty">
          <div className="wx-empty-title">{t('keys.loadErrorTitle')}</div>
          <p className="wx-empty-text">{error}</p>
          <Button icon={<ReloadOutlined />} onClick={() => void load()}>
            {t('common.retry')}
          </Button>
        </div>
      ) : keys.length === 0 ? (
          <div className="wx-empty">
            <div className="wx-empty-title">{t('keys.emptyTitle')}</div>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreateOpen(true)}>
              {t('keys.firstKey')}
            </Button>
          </div>
        ) : isPhone ? (
          keys.map((rec) => (
            <div key={rec.id} style={{ padding: '12px 0', borderTop: '1px solid #e7edef' }}>
              <Space direction="vertical" size={4} style={{ width: '100%' }}>
                <Space wrap>
                  <Typography.Text strong>{rec.name}</Typography.Text>
                  {rec.revoked_at ? <StatusTag color="error">{t('keys.closed')}</StatusTag> : <StatusTag color="success">{t('keys.active')}</StatusTag>}
                </Space>
                <Typography.Text code className="wx-confidential-code">
                  {rec.prefix}••••••••
                </Typography.Text>
                <Typography.Text type="secondary">
                  {instanceName(rec.instance_id)} · {formatDateTime(rec.created_at)}
                </Typography.Text>
                <Typography.Text type="secondary">
                  {rec.last_used_at
                    ? t('keys.lastUsedLine', { time: formatDateTime(rec.last_used_at) })
                    : t('keys.neverUsed')}
                </Typography.Text>
                {actions(rec)}
              </Space>
            </div>
          ))
        ) : (
          <Table<ApiKeyRecord>
            rowKey="id"
            dataSource={keys}
            pagination={TABLE_PAGINATION}
            scroll={{ x: 1180 }}
            columns={[
              { title: t('keys.col.name'), dataIndex: 'name', width: 220 },
              {
                title: t('keys.col.key'),
                width: 220,
                render: (_, rec) => <Typography.Text code className="wx-confidential-code">{rec.prefix}••••••••</Typography.Text>,
              },
              { title: t('keys.col.for'), width: 180, render: (_, rec) => instanceName(rec.instance_id) },
              { title: t('keys.col.created'), width: 180, render: (_, rec) => formatDateTime(rec.created_at) },
              {
                title: t('keys.col.lastUsed'),
                width: 180,
                render: (_, rec) =>
                  rec.last_used_at ? formatDateTime(rec.last_used_at) : t('keys.neverUsed'),
              },
              {
                title: t('common.status'),
                width: 130,
                render: (_, rec) =>
                  rec.revoked_at ? <StatusTag color="error">{t('keys.closed')}</StatusTag> : <StatusTag color="success">{t('keys.active')}</StatusTag>,
              },
              { title: t('common.action'), width: 140, render: (_, rec) => actions(rec) },
            ]}
          />
        )}

      <Modal
        title={t('keys.create.title')}
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={() => void doCreate()}
        okText={t('keys.create.ok')}
        cancelText={t('common.cancel')}
        confirmLoading={creating}
      >
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <Field id="keys-create-name" label={t('keys.create.nameLabel')}>
          <Input
            id="keys-create-name"
            placeholder={t('keys.create.namePlaceholder')}
            value={createName}
            onChange={(e) => setCreateName(e.target.value)}
            onPressEnter={() => void doCreate()}
          />
          </Field>
          <Field id="keys-create-scope" label={t('keys.create.scopeLabel')}>
          <Select
            id="keys-create-scope"
            allowClear
            placeholder={t('keys.create.scopePlaceholder')}
            value={createInstance}
            onChange={setCreateInstance}
            style={{ width: '100%' }}
            options={instances.map((i) => ({ value: i.id, label: i.name }))}
          />
          </Field>
          <Typography.Text type="secondary">{t('keys.create.scopeHelp')}</Typography.Text>
        </Space>
      </Modal>

      <Modal
        title={t('keys.new.title')}
        open={newKey !== ''}
        onCancel={closeNewKey}
        maskClosable={false}
        footer={[
          <Button key="ok" onClick={closeNewKey}>
            {t('keys.understood')}
          </Button>,
          <Button
            key="copy"
            type="primary"
            icon={keyCopied ? <CheckOutlined /> : <CopyOutlined />}
            onClick={() => void copyText(newKey)}
          >
            {keyCopied ? t('keys.copied') : t('keys.copyKey')}
          </Button>,
        ]}
      >
        <Alert
          type="warning"
          showIcon
          message={t('keys.new.warnTitle')}
          description={t('keys.new.warnDesc')}
          style={{ marginBottom: 12 }}
        />
        <div className="wx-confidential-box">
          <div style={{ marginBottom: 8 }}>
            <RiskTag kind="confidential" />
          </div>
        <Input.TextArea
          readOnly
          aria-label={t('login.apiKey')}
          value={newKey}
          autoSize={{ minRows: 2, maxRows: 4 }}
          onFocus={(e) => e.target.select()}
          style={{ fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace' }}
        />
        </div>
      </Modal>
    </Card>
  );
}
