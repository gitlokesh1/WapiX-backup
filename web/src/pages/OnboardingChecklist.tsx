import { useEffect, useState } from 'react';
import { Button, Space, Typography } from 'antd';
import { api, keysApi, messagesApi, webhooksApi } from '../api';
import { useI18n, type MessageKey } from '../i18n';

// Onboarding checklist — customer ke home
// (Instances) page par 5 kadam, har kadam asal sthiti se:
// instance banaya → WhatsApp link → API key → webhook → pehla
// message. Sab poora ho jaye ya customer band kar de to nahi
// dikhta; band karna localStorage me customer ke hisaab se
// yaad rehta hai.

const DISMISS_PREFIX = 'wapix_onboarding_dismissed:';

interface StepDef {
  key: string;
  label: MessageKey;
  help: MessageKey;
  page: string;
}

const STEPS: StepDef[] = [
  {
    key: 'instance',
    label: 'onboarding.step.instance',
    help: 'onboarding.step.instanceHelp',
    page: 'instances',
  },
  {
    key: 'link',
    label: 'onboarding.step.link',
    help: 'onboarding.step.linkHelp',
    page: 'instances',
  },
  {
    key: 'apiKey',
    label: 'onboarding.step.apiKey',
    help: 'onboarding.step.apiKeyHelp',
    page: 'api-keys',
  },
  {
    key: 'webhook',
    label: 'onboarding.step.webhook',
    help: 'onboarding.step.webhookHelp',
    page: 'webhooks',
  },
  {
    key: 'message',
    label: 'onboarding.step.message',
    help: 'onboarding.step.messageHelp',
    page: 'instances',
  },
];

export default function OnboardingChecklist({
  apiKey,
  customerKey,
  onNavigate,
}: {
  apiKey: string;
  // Customer ki pehchan (id ya email) — dismiss isi se yaad rehta hai.
  customerKey: string;
  onNavigate: (page: string) => void;
}) {
  const { t } = useI18n();
  const [done, setDone] = useState<boolean[] | null>(null);
  const [dismissed, setDismissed] = useState(false);

  useEffect(() => {
    if (!customerKey) return;
    try {
      setDismissed(localStorage.getItem(DISMISS_PREFIX + customerKey) === '1');
    } catch {
      setDismissed(false);
    }
  }, [customerKey]);

  useEffect(() => {
    if (!apiKey || !customerKey || dismissed) return;
    let alive = true;
    void (async () => {
      const [instances, keys, usage] = await Promise.allSettled([
        api.listInstances(apiKey),
        keysApi.list(apiKey),
        messagesApi.usage(apiKey),
      ]);
      const insts = instances.status === 'fulfilled' ? instances.value : [];
      // Webhook ke liye har instance nahi — pehle kuch hi jaancho,
      // ek par bhi laga ho to kadam poora hai.
      let webhookSet = false;
      if (insts.length > 0) {
        const checks = await Promise.allSettled(
          insts.slice(0, 5).map((inst) => webhooksApi.get(apiKey, inst.id)),
        );
        webhookSet = checks.some(
          (c) => c.status === 'fulfilled' && (c.value.status === 'set' || !!c.value.url),
        );
      }
      if (!alive) return;
      // Saari jaanch fail (jaise maintenance) to checklist hi
      // chhupa do — galat "baaki hai" dikhana theek nahi.
      if (
        instances.status === 'rejected' &&
        keys.status === 'rejected' &&
        usage.status === 'rejected'
      ) {
        setDone(null);
        return;
      }
      setDone([
        insts.length > 0,
        insts.some((inst) => inst.state === 'connected'),
        keys.status === 'fulfilled' && keys.value.some((k) => !k.revoked_at),
        webhookSet,
        usage.status === 'fulfilled' && usage.value.all_time.total > 0,
      ]);
    })();
    return () => {
      alive = false;
    };
  }, [apiKey, customerKey, dismissed]);

  if (!customerKey || dismissed || !done || done.every(Boolean)) return null;

  const dismiss = () => {
    setDismissed(true);
    try {
      localStorage.setItem(DISMISS_PREFIX + customerKey, '1');
    } catch {
      // Yaad na rahe to agli baar phir dikhega, bas.
    }
  };

  // Saada roop: koi gola-ank, hara tick ya card-dabba nahi.
  // Jo ho gaya wo ek pankti me, jo baaki hai uske saamne usi
  // page ka button — kaam waisa hi, sajawat gayi.
  const pending = STEPS.map((step, i) => ({ step, i })).filter(({ i }) => !done[i]);
  const finished = STEPS.filter((_, i) => done[i]);

  return (
    <div style={{ marginBottom: 16, paddingBottom: 14, borderBottom: '1px solid #e3ebed' }}>
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          gap: 8,
          alignItems: 'baseline',
          justifyContent: 'space-between',
        }}
      >
        <Typography.Text strong style={{ fontSize: 15 }}>
          {t('onboarding.title')}
        </Typography.Text>
        <Button type="text" size="small" onClick={dismiss}>
          {t('onboarding.dismiss')}
        </Button>
      </div>
      <Typography.Text type="secondary" style={{ display: 'block', margin: '2px 0 10px' }}>
        {t('onboarding.sub')}
      </Typography.Text>
      {finished.length > 0 && (
        <Typography.Text type="secondary" style={{ display: 'block', marginBottom: 8 }}>
          {t('onboarding.done')}: {finished.map((step) => t(step.label)).join(' · ')}
        </Typography.Text>
      )}
      <Space direction="vertical" size={10} style={{ width: '100%' }}>
        {pending.map(({ step }) => (
          <div
            key={step.key}
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              gap: 10,
              alignItems: 'center',
              justifyContent: 'space-between',
            }}
          >
            <span style={{ minWidth: 0, flex: '1 1 240px' }}>
              <Typography.Text strong style={{ display: 'block' }}>
                {t(step.label)}
              </Typography.Text>
              <Typography.Text type="secondary" style={{ fontSize: 12.5 }}>
                {t(step.help)}
              </Typography.Text>
            </span>
            <Button size="small" type="primary" onClick={() => onNavigate(step.page)}>
              {t('onboarding.go')}
            </Button>
          </div>
        ))}
      </Space>
    </div>
  );
}
