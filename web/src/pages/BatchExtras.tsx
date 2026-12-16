import { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  App,
  Button,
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
  TimePicker,
  Typography,
} from 'antd';
import { DeleteOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import dayjs from 'dayjs';
import {
  batchApi,
  type ApiError,
  type Batch,
  type BatchAuditEntry,
  type BatchClick,
  type BatchKind,
  type BatchSettings,
  type SavedBatchPreset,
} from '../api';
import { serverCodeKey, serverErrorKey, useI18n, type MessageKey } from '../i18n';
import { Field, TABLE_PAGINATION } from '../ui';

// Batch ke extra hisse — sandesh ke prakar (poll / voice /
// location / contact / sticker / status), bhasha-sandesh,
// dohraav, follow-up, A/B test, ek-aadmi seema, manzoori,
// save kiye preset, aur report ke poll/A-B/click/audit hisse.
// Asal form aur batch suchi SpecialFeatures.tsx me hai; ye file
// sirf ye extra hisse deti hai taaki wo file aur na phoole.

export type ExtraBatchSettings = Pick<
  BatchSettings,
  | 'kind'
  | 'poll'
  | 'voice_url'
  | 'location'
  | 'contact'
  | 'sticker_url'
  | 'status'
  | 'group_mentions'
  | 'language_messages'
  | 'name_image'
  | 'link_preview'
  | 'segment_label'
  | 'repeat'
  | 'followup'
  | 'ab_test'
  | 'preset_name'
  | 'recipient_limit_days'
  | 'recipient_limit_count'
  | 'require_approval'
>;

export function defaultExtraBatchSettings(): ExtraBatchSettings {
  return {
    kind: 'text',
    poll: { question: '', options: ['', ''] },
    voice_url: '',
    location: { lat: 0, lng: 0, name: '', address: '' },
    contact: { name: '', phone: '' },
    sticker_url: '',
    status: { type: 'text', text: '', media_url: '' },
    group_mentions: false,
    language_messages: { en: '', hi: '', zh: '' },
    name_image: false,
    link_preview: true,
    segment_label: '',
    repeat: { every: '', time: '' },
    followup: { after_days: 0, messages: [] },
    ab_test: false,
    preset_name: '',
    recipient_limit_days: 0,
    recipient_limit_count: 0,
    require_approval: false,
  };
}

// Aadha settings (preset / chalta batch) poora karo — andar ke
// hisse (poll, location...) bhi default se bhar jate hain taaki
// form kabhi undefined par na atke.
export function mergeBatchSettings(
  partial: Partial<BatchSettings> | null | undefined,
  fallback: BatchSettings,
): BatchSettings {
  const p = partial ?? {};
  return {
    ...fallback,
    ...p,
    quiet_hours: { ...fallback.quiet_hours, ...(p.quiet_hours ?? {}) },
    poll: { ...fallback.poll, ...(p.poll ?? {}) },
    location: { ...fallback.location, ...(p.location ?? {}) },
    contact: { ...fallback.contact, ...(p.contact ?? {}) },
    status: { ...fallback.status, ...(p.status ?? {}) },
    language_messages: {
      ...fallback.language_messages,
      ...(p.language_messages ?? {}),
    },
    repeat: { ...fallback.repeat, ...(p.repeat ?? {}) },
    followup: { ...fallback.followup, ...(p.followup ?? {}) },
  };
}

// Har prakar ke neeche ek line ka fayda — tile par dikhta hai,
// taaki chunav takneeki naam se nahi, kaam se ho.
export const KIND_HELP: Record<BatchKind, MessageKey> = {
  text: 'sf.kind.textHelp',
  poll: 'sf.kind.pollHelp',
  voice: 'sf.kind.voiceHelp',
  location: 'sf.kind.locationHelp',
  contact: 'sf.kind.contactHelp',
  sticker: 'sf.kind.stickerHelp',
  status: 'sf.kind.statusHelp',
};

export const KIND_LABEL: Record<BatchKind, MessageKey> = {
  text: 'sf.kind.text',
  poll: 'sf.kind.poll',
  voice: 'sf.kind.voice',
  location: 'sf.kind.location',
  contact: 'sf.kind.contact',
  sticker: 'sf.kind.sticker',
  status: 'sf.kind.status',
};

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value.trim());
    return url.protocol === 'http:' || url.protocol === 'https:';
  } catch {
    return false;
  }
}

// Extra settings ki jaanch — galti ho to usi bhasha ka sandesh-kunji
// laut-ta hai; form wahi dikhakar ruk jata hai.
export function validateExtraBatchSettings(
  s: BatchSettings,
  cleanTemplates: string[],
): MessageKey | null {
  if (s.kind === 'poll') {
    if (!s.poll.question.trim()) return 'sf.need.pollQuestion';
    if (s.poll.options.map((o) => o.trim()).filter(Boolean).length < 2) {
      return 'sf.need.pollOptions';
    }
  }
  if (s.kind === 'voice' && !isHttpUrl(s.voice_url)) return 'sf.need.voiceUrl';
  if (s.kind === 'sticker' && !isHttpUrl(s.sticker_url)) return 'sf.need.stickerUrl';
  if (s.kind === 'location') {
    const { lat, lng } = s.location;
    if (
      !Number.isFinite(lat) || lat < -90 || lat > 90 ||
      !Number.isFinite(lng) || lng < -180 || lng > 180 ||
      (lat === 0 && lng === 0)
    ) {
      return 'sf.need.location';
    }
  }
  if (s.kind === 'contact') {
    if (!s.contact.name.trim()) return 'sf.need.contactName';
    const digits = s.contact.phone.replace(/\D/g, '');
    if (digits.length < 7 || digits.length > 15) return 'sf.need.contactPhone';
  }
  if (s.kind === 'status') {
    if (s.status.type === 'text' && !s.status.text.trim()) return 'sf.need.statusText';
    if (s.status.type !== 'text' && !isHttpUrl(s.status.media_url)) {
      return 'sf.need.statusMedia';
    }
  }
  if (s.ab_test && cleanTemplates.length < 2) return 'sf.need.abTemplates';
  if (s.repeat.every && !/^\d{2}:\d{2}$/.test(s.repeat.time)) {
    return 'sf.need.repeatTime';
  }
  if (
    s.followup.after_days > 0 &&
    s.followup.messages.map((m) => m.trim()).filter(Boolean).length === 0
  ) {
    return 'sf.need.followup';
  }
  return null;
}

// Bhejte samay ke saaf maan — khaali panktiyaan hati hui.
export function cleanExtraBatchSettings(s: BatchSettings): BatchSettings {
  return {
    ...s,
    poll: {
      question: s.poll.question.trim(),
      options: s.poll.options.map((o) => o.trim()).filter(Boolean),
    },
    voice_url: s.voice_url.trim(),
    location: {
      ...s.location,
      name: s.location.name.trim(),
      address: s.location.address.trim(),
    },
    contact: {
      name: s.contact.name.trim(),
      phone: s.contact.phone.replace(/\D/g, ''),
    },
    sticker_url: s.sticker_url.trim(),
    status: {
      ...s.status,
      text: s.status.text.trim(),
      media_url: s.status.media_url.trim(),
    },
    language_messages: {
      en: s.language_messages.en.trim(),
      hi: s.language_messages.hi.trim(),
      zh: s.language_messages.zh.trim(),
    },
    segment_label: s.segment_label.trim(),
    preset_name: s.preset_name.trim(),
    followup: {
      after_days: Math.max(0, Math.round(s.followup.after_days)),
      messages: s.followup.messages.map((m) => m.trim()).filter(Boolean),
    },
  };
}

interface SectionProps {
  settings: BatchSettings;
  patch: (patch: Partial<BatchSettings>) => void;
  readOnly: boolean;
  isPhone: boolean;
}

function helpText(text: string) {
  return <div style={{ fontSize: 12, color: '#5c6f76', marginTop: 6 }}>{text}</div>;
}

function SwitchRow({
  label,
  help,
  checked,
  disabled,
  onChange,
}: {
  label: string;
  help: string;
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <Space align="start" size={10}>
      <Switch aria-label={label} checked={checked} disabled={disabled} onChange={onChange} />
      <span>
        <strong>{label}</strong>
        <div style={{ fontSize: 12, color: '#5c6f76' }}>{help}</div>
      </span>
    </Space>
  );
}

// --- Kind chunav + usi kind ke hisse ---
export function MessageKindCard({ settings, patch, readOnly, isPhone }: SectionProps) {
  const { t } = useI18n();
  const gridStyle = {
    display: 'grid',
    gridTemplateColumns: `repeat(auto-fit, minmax(${isPhone ? 140 : 180}px, 1fr))`,
    gap: 14,
  } as const;
  const kinds = Object.keys(KIND_LABEL) as BatchKind[];

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <Field id="sf-kind" label={t('sf.kind.label')}>
          {/* Saada radio suchi — tile, icon aur hara tick-gola nahi.
              Naam ke saath ek pankti me ye bhi ki wo prakar karta kya hai. */}
          <div role="radiogroup" aria-label={t('sf.kind.label')}>
            {kinds.map((kind) => {
              const active = settings.kind === kind;
              return (
                <label
                  key={kind}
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
                    name="sf-kind"
                    checked={active}
                    disabled={readOnly}
                    onChange={() => patch({ kind })}
                    style={{ marginTop: 4, accentColor: '#0e7c86' }}
                  />
                  <span>
                    <strong style={active ? { color: '#0a6670' } : undefined}>
                      {t(KIND_LABEL[kind])}
                    </strong>
                    <span style={{ display: 'block', fontSize: 12.5, color: '#5c6f76', lineHeight: 1.5 }}>
                      {t(KIND_HELP[kind])}
                    </span>
                  </span>
                </label>
              );
            })}
          </div>
        </Field>

        {settings.kind === 'poll' && (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <Field id="sf-poll-question" label={t('sf.poll.question')}>
              <Input
                id="sf-poll-question"
                placeholder={t('sf.poll.questionPlaceholder')}
                value={settings.poll.question}
                disabled={readOnly}
                maxLength={255}
                onChange={(e) =>
                  patch({ poll: { ...settings.poll, question: e.target.value } })
                }
              />
            </Field>
            <Field id="sf-poll-option-0" label={t('sf.poll.options')}>
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                {settings.poll.options.map((option, idx) => (
                  <Space.Compact key={idx} style={{ width: '100%' }}>
                    <Input
                      id={`sf-poll-option-${idx}`}
                      aria-label={t('sf.poll.optionPlaceholder', { n: idx + 1 })}
                      placeholder={t('sf.poll.optionPlaceholder', { n: idx + 1 })}
                      value={option}
                      disabled={readOnly}
                      maxLength={100}
                      onChange={(e) =>
                        patch({
                          poll: {
                            ...settings.poll,
                            options: settings.poll.options.map((o, i) =>
                              i === idx ? e.target.value : o,
                            ),
                          },
                        })
                      }
                    />
                    {settings.poll.options.length > 2 && (
                      <Button
                        icon={<DeleteOutlined />}
                        aria-label={t('sf.poll.removeOption')}
                        disabled={readOnly}
                        onClick={() =>
                          patch({
                            poll: {
                              ...settings.poll,
                              options: settings.poll.options.filter((_, i) => i !== idx),
                            },
                          })
                        }
                      />
                    )}
                  </Space.Compact>
                ))}
                <div>
                  <Button
                    size="small"
                    icon={<PlusOutlined />}
                    disabled={readOnly || settings.poll.options.length >= 12}
                    onClick={() =>
                      patch({
                        poll: { ...settings.poll, options: [...settings.poll.options, ''] },
                      })
                    }
                  >
                    {t('sf.poll.addOption')}
                  </Button>
                </div>
                {helpText(t('sf.poll.help'))}
              </Space>
            </Field>
          </Space>
        )}

        {settings.kind === 'voice' && (
          <Field id="sf-voice-url" label={t('sf.voice.url')}>
            <Input
              id="sf-voice-url"
              placeholder="https://example.com/voice.ogg"
              value={settings.voice_url}
              disabled={readOnly}
              inputMode="url"
              autoComplete="off"
              onChange={(e) => patch({ voice_url: e.target.value })}
            />
            {helpText(t('sf.voice.help'))}
          </Field>
        )}

        {settings.kind === 'location' && (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <div style={gridStyle}>
              <Field id="sf-location-lat" label={t('sf.location.lat')}>
                <InputNumber
                  id="sf-location-lat"
                  value={settings.location.lat}
                  min={-90}
                  max={90}
                  step={0.000001}
                  disabled={readOnly}
                  onChange={(v) =>
                    patch({
                      location: {
                        ...settings.location,
                        lat: typeof v === 'number' && Number.isFinite(v) ? v : 0,
                      },
                    })
                  }
                  style={{ width: '100%' }}
                />
              </Field>
              <Field id="sf-location-lng" label={t('sf.location.lng')}>
                <InputNumber
                  id="sf-location-lng"
                  value={settings.location.lng}
                  min={-180}
                  max={180}
                  step={0.000001}
                  disabled={readOnly}
                  onChange={(v) =>
                    patch({
                      location: {
                        ...settings.location,
                        lng: typeof v === 'number' && Number.isFinite(v) ? v : 0,
                      },
                    })
                  }
                  style={{ width: '100%' }}
                />
              </Field>
              <Field id="sf-location-name" label={t('sf.location.name')}>
                <Input
                  id="sf-location-name"
                  placeholder={t('sf.location.namePlaceholder')}
                  value={settings.location.name}
                  disabled={readOnly}
                  onChange={(e) =>
                    patch({ location: { ...settings.location, name: e.target.value } })
                  }
                />
              </Field>
              <Field id="sf-location-address" label={t('sf.location.address')}>
                <Input
                  id="sf-location-address"
                  placeholder={t('sf.location.addressPlaceholder')}
                  value={settings.location.address}
                  disabled={readOnly}
                  onChange={(e) =>
                    patch({ location: { ...settings.location, address: e.target.value } })
                  }
                />
              </Field>
            </div>
            {helpText(t('sf.location.help'))}
          </Space>
        )}

        {settings.kind === 'contact' && (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <div style={gridStyle}>
              <Field id="sf-contact-name" label={t('sf.contact.name')}>
                <Input
                  id="sf-contact-name"
                  placeholder={t('sf.contact.namePlaceholder')}
                  value={settings.contact.name}
                  disabled={readOnly}
                  onChange={(e) =>
                    patch({ contact: { ...settings.contact, name: e.target.value } })
                  }
                />
              </Field>
              <Field id="sf-contact-phone" label={t('sf.contact.phone')}>
                <Input
                  id="sf-contact-phone"
                  placeholder="919876543210"
                  value={settings.contact.phone}
                  disabled={readOnly}
                  inputMode="tel"
                  autoComplete="tel"
                  onChange={(e) =>
                    patch({ contact: { ...settings.contact, phone: e.target.value } })
                  }
                />
              </Field>
            </div>
            {helpText(t('sf.contact.help'))}
          </Space>
        )}

        {settings.kind === 'sticker' && (
          <Field id="sf-sticker-url" label={t('sf.sticker.url')}>
            <Input
              id="sf-sticker-url"
              placeholder="https://example.com/sticker.webp"
              value={settings.sticker_url}
              disabled={readOnly}
              inputMode="url"
              autoComplete="off"
              onChange={(e) => patch({ sticker_url: e.target.value })}
            />
            {helpText(t('sf.sticker.help'))}
          </Field>
        )}

        {settings.kind === 'status' && (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <Field id="sf-status-type" label={t('sf.status.type')}>
              <Select
                id="sf-status-type"
                value={settings.status.type}
                disabled={readOnly}
                onChange={(value) =>
                  patch({ status: { ...settings.status, type: value } })
                }
                options={[
                  { value: 'text', label: t('sf.status.typeText') },
                  { value: 'image', label: t('sf.status.typeImage') },
                  { value: 'video', label: t('sf.status.typeVideo') },
                ]}
                style={{ width: '100%', maxWidth: isPhone ? undefined : 320 }}
              />
            </Field>
            <Field id="sf-status-text" label={t('sf.status.text')}>
              <Input.TextArea
                id="sf-status-text"
                placeholder={t('sf.status.textPlaceholder')}
                value={settings.status.text}
                disabled={readOnly}
                autoSize={{ minRows: 2, maxRows: 5 }}
                onChange={(e) =>
                  patch({ status: { ...settings.status, text: e.target.value } })
                }
              />
            </Field>
            {settings.status.type !== 'text' && (
              <Field id="sf-status-media" label={t('sf.status.mediaUrl')}>
                <Input
                  id="sf-status-media"
                  placeholder={
                    settings.status.type === 'video'
                      ? 'https://example.com/status.mp4'
                      : 'https://example.com/status.jpg'
                  }
                  value={settings.status.media_url}
                  disabled={readOnly}
                  inputMode="url"
                  autoComplete="off"
                  onChange={(e) =>
                    patch({ status: { ...settings.status, media_url: e.target.value } })
                  }
                />
              </Field>
            )}
            {helpText(t('sf.status.help'))}
          </Space>
        )}
    </Space>
  );
}

// --- Bhasha sandesh, switch, repeat, follow-up, A/B, seema ---
export function AdvancedOptionsCard({ settings, patch, readOnly, isPhone }: SectionProps) {
  const { t } = useI18n();
  const gridStyle = {
    display: 'grid',
    gridTemplateColumns: `repeat(auto-fit, minmax(${isPhone ? 140 : 180}px, 1fr))`,
    gap: 14,
  } as const;
  const langFields: { key: 'en' | 'hi' | 'zh'; label: MessageKey }[] = [
    { key: 'en', label: 'sf.language.en' },
    { key: 'hi', label: 'sf.language.hi' },
    { key: 'zh', label: 'sf.language.zh' },
  ];
  const followupShown =
    settings.followup.messages.length > 0 ? settings.followup.messages : [''];

  return (
    <Space direction="vertical" size={20} style={{ width: '100%' }}>
        <div style={{ fontSize: 13, color: '#5c6f76' }}>{t('sf.advanced.help')}</div>

        <div>
          <Typography.Text strong>{t('sf.advanced.switchesTitle')}</Typography.Text>
        <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 12 }}>
          <SwitchRow
            label={t('sf.groupMentions')}
            help={t('sf.groupMentions.help')}
            checked={settings.group_mentions}
            disabled={readOnly}
            onChange={(checked) => patch({ group_mentions: checked })}
          />
          <SwitchRow
            label={t('sf.nameImage')}
            help={t('sf.nameImage.help')}
            checked={settings.name_image}
            disabled={readOnly}
            onChange={(checked) => patch({ name_image: checked })}
          />
          <SwitchRow
            label={t('sf.linkPreview')}
            help={t('sf.linkPreview.help')}
            checked={settings.link_preview}
            disabled={readOnly}
            onChange={(checked) => patch({ link_preview: checked })}
          />
          <SwitchRow
            label={t('sf.abTest')}
            help={t('sf.abTest.help')}
            checked={settings.ab_test}
            disabled={readOnly}
            onChange={(checked) => patch({ ab_test: checked })}
          />
          <SwitchRow
            label={t('sf.requireApproval')}
            help={t('sf.requireApproval.help')}
            checked={settings.require_approval}
            disabled={readOnly}
            onChange={(checked) => patch({ require_approval: checked })}
          />
        </Space>
        <div style={{ maxWidth: isPhone ? undefined : 420, marginTop: 16 }}>
          <Field id="sf-segment-label" label={t('sf.segment.label')}>
            <Input
              id="sf-segment-label"
              placeholder={t('sf.segment.placeholder')}
              value={settings.segment_label}
              disabled={readOnly}
              maxLength={80}
              onChange={(e) => patch({ segment_label: e.target.value })}
            />
            {helpText(t('sf.segment.help'))}
          </Field>
        </div>
        </div>

        <div>
          <Typography.Text strong>
            {t('sf.language.title')}
          </Typography.Text>
          {helpText(t('sf.language.help'))}
          <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 12 }}>
            {langFields.map(({ key, label }) => (
              <Field key={key} id={`sf-language-${key}`} label={t(label)}>
                <Input.TextArea
                  id={`sf-language-${key}`}
                  placeholder={t('sf.language.placeholder')}
                  value={settings.language_messages[key]}
                  disabled={readOnly}
                  autoSize={{ minRows: 2, maxRows: 5 }}
                  onChange={(e) =>
                    patch({
                      language_messages: {
                        ...settings.language_messages,
                        [key]: e.target.value,
                      },
                    })
                  }
                />
              </Field>
            ))}
          </Space>
        </div>

        <div>
          <Typography.Text strong>{t('sf.advanced.scheduleTitle')}</Typography.Text>
        <div style={{ ...gridStyle, marginTop: 12 }}>
          <Field id="sf-repeat-every" label={t('sf.repeat.label')}>
            <Select
              id="sf-repeat-every"
              value={settings.repeat.every}
              disabled={readOnly}
              onChange={(value) =>
                patch({
                  repeat: {
                    every: value,
                    time: value ? settings.repeat.time || '10:00' : '',
                    timezone: value
                      ? settings.repeat.timezone ||
                        Intl.DateTimeFormat().resolvedOptions().timeZone ||
                        'Asia/Kolkata'
                      : '',
                  },
                })
              }
              options={[
                { value: '', label: t('sf.repeat.off') },
                { value: 'daily', label: t('sf.repeat.daily') },
                { value: 'weekly', label: t('sf.repeat.weekly') },
                { value: 'monthly', label: t('sf.repeat.monthly') },
              ]}
              style={{ width: '100%' }}
            />
            {helpText(t('sf.repeat.help'))}
          </Field>
          <Field id="sf-repeat-time" label={t('sf.repeat.time')}>
            <TimePicker
              id="sf-repeat-time"
              format="HH:mm"
              minuteStep={5}
              inputReadOnly
              allowClear
              disabled={readOnly || !settings.repeat.every}
              value={
                /^\d{2}:\d{2}$/.test(settings.repeat.time)
                  ? dayjs()
                      .hour(Number(settings.repeat.time.slice(0, 2)))
                      .minute(Number(settings.repeat.time.slice(3, 5)))
                      .second(0)
                  : null
              }
              onChange={(value) =>
                patch({
                  repeat: {
                    ...settings.repeat,
                    time: value ? value.format('HH:mm') : '',
                  },
                })
              }
              style={{ width: '100%' }}
            />
            {helpText(t('sf.repeat.timeHelp'))}
          </Field>
        </div>

        <div style={{ marginTop: 16 }}>
          <Typography.Text strong>
            {t('sf.followup.title')}
          </Typography.Text>
          {helpText(t('sf.followup.help'))}
          <Space direction="vertical" size={12} style={{ width: '100%', marginTop: 12 }}>
            <div style={{ maxWidth: isPhone ? undefined : 280 }}>
              <Field id="sf-followup-days" label={t('sf.followup.afterDays')}>
                <InputNumber
                  id="sf-followup-days"
                  value={settings.followup.after_days}
                  min={0}
                  max={365}
                  disabled={readOnly}
                  onChange={(v) =>
                    patch({
                      followup: {
                        ...settings.followup,
                        after_days:
                          typeof v === 'number' && Number.isFinite(v)
                            ? Math.max(0, Math.round(v))
                            : 0,
                      },
                    })
                  }
                  style={{ width: '100%' }}
                />
                {helpText(t('sf.followup.daysHelp'))}
              </Field>
            </div>
            <Field id="sf-followup-message-0" label={t('sf.followup.messages')}>
              <Space direction="vertical" size={8} style={{ width: '100%' }}>
                {followupShown.map((message, idx) => (
                  <Space.Compact key={idx} style={{ width: '100%', alignItems: 'stretch' }}>
                    <Input.TextArea
                      id={`sf-followup-message-${idx}`}
                      aria-label={t('sf.followup.messagePlaceholder', { n: idx + 1 })}
                      placeholder={t('sf.followup.messagePlaceholder', { n: idx + 1 })}
                      value={message}
                      disabled={readOnly}
                      autoSize={{ minRows: 2, maxRows: 5 }}
                      onChange={(e) =>
                        patch({
                          followup: {
                            ...settings.followup,
                            messages: followupShown.map((m, i) =>
                              i === idx ? e.target.value : m,
                            ),
                          },
                        })
                      }
                    />
                    {followupShown.length > 1 && (
                      <Button
                        icon={<DeleteOutlined />}
                        aria-label={t('sf.followup.remove')}
                        disabled={readOnly}
                        onClick={() =>
                          patch({
                            followup: {
                              ...settings.followup,
                              messages: followupShown.filter((_, i) => i !== idx),
                            },
                          })
                        }
                      />
                    )}
                  </Space.Compact>
                ))}
                <div>
                  <Button
                    size="small"
                    icon={<PlusOutlined />}
                    disabled={readOnly}
                    onClick={() =>
                      patch({
                        followup: {
                          ...settings.followup,
                          messages: [...followupShown, ''],
                        },
                      })
                    }
                  >
                    {t('sf.followup.add')}
                  </Button>
                </div>
              </Space>
            </Field>
          </Space>
        </div>
        </div>

        <div>
          <Typography.Text strong>{t('sf.advanced.limitTitle')}</Typography.Text>
        <div style={{ ...gridStyle, marginTop: 12 }}>
          <Field id="sf-recipient-limit-days" label={t('sf.recipientLimit.days')}>
            <InputNumber
              id="sf-recipient-limit-days"
              value={settings.recipient_limit_days}
              min={0}
              max={365}
              disabled={readOnly}
              onChange={(v) =>
                patch({
                  recipient_limit_days:
                    typeof v === 'number' && Number.isFinite(v)
                      ? Math.max(0, Math.round(v))
                      : 0,
                })
              }
              style={{ width: '100%' }}
            />
            {helpText(t('sf.recipientLimit.daysHelp'))}
          </Field>
          <Field id="sf-recipient-limit-count" label={t('sf.recipientLimit.count')}>
            <InputNumber
              id="sf-recipient-limit-count"
              value={settings.recipient_limit_count}
              min={0}
              max={1000}
              disabled={readOnly}
              onChange={(v) =>
                patch({
                  recipient_limit_count:
                    typeof v === 'number' && Number.isFinite(v)
                      ? Math.max(0, Math.round(v))
                      : 0,
                })
              }
              style={{ width: '100%' }}
            />
            {helpText(t('sf.recipientLimit.countHelp'))}
          </Field>
        </div>
        </div>
    </Space>
  );
}

// --- Save kiye preset: upar ek-tap chip, save aakhri kadam me ---
// Pehli baar aane wale ke liye khaali preset card sirf uljhan
// tha, isliye jab tak koi preset save na ho ye hissa dikhta hi
// nahi. Save karne ka naam + button aakhri kadam (Step 4) me
// hai, jahan form bhara hua hota hai.
export function SavedPresetsCard({
  apiKey,
  readOnly,
  presetName,
  refreshKey,
  onApply,
}: {
  apiKey: string;
  readOnly: boolean;
  presetName: string;
  refreshKey: number;
  onApply: (preset: SavedBatchPreset) => void;
}) {
  const { t } = useI18n();
  const { message } = App.useApp();
  const [presets, setPresets] = useState<SavedBatchPreset[]>([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');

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

  const refresh = useCallback(async () => {
    try {
      const list = await batchApi.listPresets(apiKey);
      setPresets(list);
      setError('');
    } catch (e) {
      setError(errText(e, 'sf.presets.loadFailed'));
    }
  }, [apiKey, errText]);

  useEffect(() => {
    void refresh();
  }, [refresh, refreshKey]);

  const remove = async (preset: SavedBatchPreset) => {
    setBusy(`delete:${preset.id || preset.name}`);
    try {
      await batchApi.deletePreset(apiKey, preset);
      message.success(t('sf.presets.deleted'));
      setPresets((prev) => prev.filter((item) => item !== preset));
      void refresh();
    } catch (e) {
      message.error(errText(e, 'sf.presets.deleteFailed'));
    } finally {
      setBusy('');
    }
  };

  // Khaali haalat me kuchh nahi — pehla kadam hi margdarshan hai.
  if (presets.length === 0 && !error) return null;

  return (
    <div>
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          gap: 8,
          alignItems: 'center',
          justifyContent: 'space-between',
          marginBottom: 8,
        }}
      >
        <Typography.Text strong style={{ fontSize: 15 }}>
          {t('sf.presets.title')}
        </Typography.Text>
        <Button size="small" icon={<ReloadOutlined />} onClick={() => void refresh()}>
          {t('common.refresh')}
        </Button>
      </div>
      <Space direction="vertical" size={12} style={{ width: '100%' }}>
        <div style={{ fontSize: 13, color: '#5c6f76' }}>{t('sf.presets.tapApply')}</div>
        {error && presets.length === 0 ? (
          <Alert
            type="warning"
            showIcon
            message={t('sf.presets.loadFailed')}
            description={error}
          />
        ) : (
          <Space wrap size={8}>
            {presets.map((preset) => {
              const active = presetName.trim() !== '' && presetName.trim() === preset.name;
              return (
                <span key={preset.id || preset.name} style={{ display: 'inline-flex', gap: 2 }}>
                  <Button
                    size="small"
                    type={active ? 'primary' : 'default'}
                    disabled={readOnly}
                    onClick={() => {
                      onApply(preset);
                      message.success(t('sf.presets.applied'));
                    }}
                  >
                    {preset.name}
                  </Button>
                  {!readOnly && (
                    <Popconfirm
                      title={t('sf.presets.deleteConfirmTitle')}
                      description={t('sf.presets.deleteConfirmText', {
                        name: preset.name,
                      })}
                      okText={t('common.delete')}
                      okButtonProps={{ danger: true }}
                      cancelText={t('common.cancel')}
                      onConfirm={() => void remove(preset)}
                    >
                      <Button
                        type="text"
                        size="small"
                        danger
                        icon={<DeleteOutlined />}
                        aria-label={t('sf.presets.delete')}
                        loading={busy === `delete:${preset.id || preset.name}`}
                      />
                    </Popconfirm>
                  )}
                </span>
              );
            })}
          </Space>
        )}
      </Space>
    </div>
  );
}

// Aakhri kadam me preset save — naam aur button saath-saath,
// taaki "naam kahan dun" wali uljhan hi na ho.
export function SavePresetControl({
  apiKey,
  readOnly,
  isPhone,
  presetName,
  onPresetName,
  messages,
  settings,
  onSaved,
}: {
  apiKey: string;
  readOnly: boolean;
  isPhone: boolean;
  presetName: string;
  onPresetName: (name: string) => void;
  messages: string[];
  settings: BatchSettings;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const { message } = App.useApp();
  const [busy, setBusy] = useState(false);

  const save = async () => {
    const name = presetName.trim();
    if (!name) {
      message.warning(t('sf.presets.needName'));
      document.getElementById('sf-preset-name')?.focus();
      return;
    }
    setBusy(true);
    try {
      await batchApi.savePreset(apiKey, {
        name,
        messages,
        settings: cleanExtraBatchSettings(settings),
      });
      message.success(t('sf.presets.saved'));
      onSaved();
    } catch (e) {
      const codeKey = serverCodeKey((e as ApiError)?.code);
      if (codeKey) message.error(t(codeKey));
      else if (e instanceof Error && e.message) {
        const k = serverErrorKey(e.message);
        message.error(k ? t(k) : e.message);
      } else message.error(t('sf.presets.saveFailed'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div>
      <Typography.Text strong>
        {t('sf.presets.saveHere')}
      </Typography.Text>
      <Space wrap size={10} align="end" style={{ width: '100%', marginTop: 10 }}>
        <Field id="sf-preset-name" label={t('sf.presetName.label')}>
          <Input
            id="sf-preset-name"
            placeholder={t('sf.presetName.placeholder')}
            value={presetName}
            disabled={readOnly}
            maxLength={80}
            onChange={(e) => onPresetName(e.target.value)}
            onPressEnter={() => void save()}
            style={{ width: isPhone ? 'min(320px, calc(100vw - 96px))' : 320 }}
          />
        </Field>
        <Button
          loading={busy}
          disabled={readOnly}
          onClick={() => void save()}
        >
          {t('sf.presets.save')}
        </Button>
      </Space>
      {helpText(t('sf.presetName.help'))}
    </div>
  );
}

// --- Report: poll natija + A/B natija ---
export function BatchResults({ batch }: { batch: Batch }) {
  const { t } = useI18n();
  const poll = batch.poll_results ?? [];
  const variants = batch.variant_results ?? [];
  const kind = batch.settings?.kind;
  const showPoll = poll.length > 0 || kind === 'poll';
  const showAb = variants.length > 0 || batch.settings?.ab_test === true;
  if (!showPoll && !showAb) return null;
  const pollTotal = poll.reduce((sum, r) => sum + r.count, 0);

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {showPoll && (
        <div>
          <Typography.Text strong>
            {t('sf.pollResults.title')}
          </Typography.Text>
          {poll.length === 0 ? (
            <div style={{ marginTop: 6 }}>
              <Typography.Text type="secondary">{t('sf.pollResults.empty')}</Typography.Text>
            </div>
          ) : (
            <Space direction="vertical" size={8} style={{ width: '100%', marginTop: 10 }}>
              {poll.map((result, idx) => (
                <div key={`${result.option}-${idx}`}>
                  <Space wrap size={[8, 2]} style={{ width: '100%' }}>
                    <Typography.Text>{result.option}</Typography.Text>
                    <Typography.Text type="secondary">
                      {t('sf.pollResults.votes', { count: result.count })}
                    </Typography.Text>
                    {pollTotal > 0 && (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {Math.round((result.count / pollTotal) * 100)}%
                      </Typography.Text>
                    )}
                  </Space>
                  <Progress
                    percent={pollTotal > 0 ? Math.round((result.count / pollTotal) * 100) : 0}
                    size="small"
                    showInfo={false}
                    strokeColor="#0e7c86"
                  />
                </div>
              ))}
            </Space>
          )}
        </div>
      )}
      {showAb && (
        <div>
          <Typography.Text strong>
            {t('sf.abResults.title')}
          </Typography.Text>
          {variants.length === 0 ? (
            <div style={{ marginTop: 6 }}>
              <Typography.Text type="secondary">{t('sf.abResults.empty')}</Typography.Text>
            </div>
          ) : (
            <Table
              rowKey={(r) => r.variant}
              dataSource={variants}
              pagination={false}
              scroll={{ x: 520 }}
              style={{ marginTop: 10 }}
              columns={[
                {
                  title: t('sf.results.variant'),
                  dataIndex: 'variant',
                  render: (value: string) => <strong>{value}</strong>,
                },
                {
                  title: t('sf.results.sent'),
                  dataIndex: 'sent',
                  render: (value?: number) => value ?? '—',
                },
                {
                  title: t('sf.results.failed'),
                  dataIndex: 'failed',
                  render: (value?: number) => value ?? '—',
                },
                {
                  title: t('sf.results.clicks'),
                  dataIndex: 'clicks',
                  render: (value?: number) => value ?? '—',
                },
                {
                  title: t('sf.results.replies'),
                  dataIndex: 'replies',
                  render: (value?: number) => value ?? '—',
                },
              ]}
            />
          )}
        </div>
      )}
    </Space>
  );
}

// --- Report: click suchi ---
export function LinkClicksPanel({
  clicks,
  total,
  loading,
  error,
  onRetry,
}: {
  clicks: BatchClick[] | null;
  total: number;
  loading: boolean;
  error: string;
  onRetry: () => void;
}) {
  const { t, formatDateTime } = useI18n();
  if (clicks === null && !loading && !error) return null;
  return (
    <div>
      <Space wrap size={8}>
        <Typography.Text strong>
          {t('sf.clicks.title')}
        </Typography.Text>
        {clicks !== null && (
          <Typography.Text type="secondary">
            {t('sf.clicks.total', { count: total })}
          </Typography.Text>
        )}
      </Space>
      {loading && clicks === null ? (
        <div style={{ textAlign: 'center', padding: 20 }}>
          <Spin />
        </div>
      ) : error && clicks === null ? (
        <div className="wx-empty">
          <div className="wx-empty-title">{t('sf.clicks.loadFailed')}</div>
          <p className="wx-empty-text">{error}</p>
          <Button icon={<ReloadOutlined />} onClick={onRetry}>
            {t('common.retry')}
          </Button>
        </div>
      ) : (
        <Table<BatchClick>
          rowKey={(r, idx) => r.id || `${r.phone ?? ''}-${r.link}-${idx}`}
          dataSource={clicks ?? []}
          pagination={TABLE_PAGINATION}
          scroll={{ x: 640 }}
          locale={{ emptyText: t('sf.clicks.empty') }}
          style={{ marginTop: 10 }}
          columns={[
            {
              title: t('common.number'),
              dataIndex: 'phone',
              width: 160,
              render: (value?: string, row?: BatchClick) =>
                value || row?.name || '—',
            },
            {
              title: t('sf.clicks.colLink'),
              dataIndex: 'link',
              render: (value: string) =>
                value ? (
                  <Typography.Text
                    copyable
                    ellipsis={{ tooltip: value }}
                    style={{ maxWidth: 260 }}
                  >
                    {value}
                  </Typography.Text>
                ) : (
                  '—'
                ),
            },
            {
              title: t('sf.col.variant'),
              dataIndex: 'variant',
              width: 90,
              render: (value?: string) => value || '—',
            },
            {
              title: t('sf.clicks.colCount'),
              dataIndex: 'count',
              width: 90,
            },
            {
              title: t('sf.clicks.colTime'),
              dataIndex: 'clicked_at',
              width: 180,
              render: (value?: string | null) =>
                value ? formatDateTime(value) : '—',
            },
          ]}
        />
      )}
    </div>
  );
}

// --- Report: audit / itihaas suchi ---
export function BatchAuditPanel({
  entries,
  loading,
  error,
  onRetry,
}: {
  entries: BatchAuditEntry[] | null;
  loading: boolean;
  error: string;
  onRetry: () => void;
}) {
  const { t, formatDateTime } = useI18n();
  if (entries === null && !loading && !error) return null;
  return (
    <div>
      <Typography.Text strong>{t('sf.audit.title')}</Typography.Text>
      {loading && entries === null ? (
        <div style={{ textAlign: 'center', padding: 20 }}>
          <Spin />
        </div>
      ) : error && entries === null ? (
        <div className="wx-empty">
          <div className="wx-empty-title">{t('sf.audit.loadFailed')}</div>
          <p className="wx-empty-text">{error}</p>
          <Button icon={<ReloadOutlined />} onClick={onRetry}>
            {t('common.retry')}
          </Button>
        </div>
      ) : (
        <Table<BatchAuditEntry>
          rowKey={(r, idx) => r.id || `${r.action}-${r.created_at ?? idx}`}
          dataSource={entries ?? []}
          pagination={TABLE_PAGINATION}
          scroll={{ x: 640 }}
          locale={{ emptyText: t('sf.audit.empty') }}
          style={{ marginTop: 10 }}
          columns={[
            {
              title: t('sf.audit.colTime'),
              dataIndex: 'created_at',
              width: 180,
              render: (value?: string | null) =>
                value ? formatDateTime(value) : '—',
            },
            {
              title: t('sf.audit.colActor'),
              dataIndex: 'actor',
              render: (value: string) => value || '—',
            },
            {
              title: t('sf.audit.colAction'),
              dataIndex: 'action',
              render: (value: string) => value || '—',
            },
            {
              title: t('sf.audit.colDetail'),
              dataIndex: 'detail',
              render: (value: string) => value || '—',
            },
          ]}
        />
      )}
    </div>
  );
}

// --- Chalte batch me badlav (pending ke liye) ---
export function EditBatchModal({
  batch,
  baseSettings,
  apiKey,
  readOnly,
  onClose,
  onSaved,
}: {
  batch: Batch | null;
  baseSettings: BatchSettings;
  apiKey: string;
  readOnly: boolean;
  onClose: () => void;
  onSaved: (updated: Batch) => void;
}) {
  const { t } = useI18n();
  const { message } = App.useApp();
  const [name, setName] = useState('');
  const [text, setText] = useState('');
  const [typing, setTyping] = useState(3);
  const [delayMin, setDelayMin] = useState(5);
  const [delayMax, setDelayMax] = useState(15);
  const [saving, setSaving] = useState(false);

  // Form ke maan edit me na ghusein — batch ke settings me jo
  // na ho, wahan tatasth (neutral) maan rahe, form wala nahi.
  const neutralSettings = (): BatchSettings => ({
    ...baseSettings,
    preset: '',
    scheduled_at: '',
    quiet_hours: { ...baseSettings.quiet_hours, enabled: false },
    hourly_limit: 0,
    daily_limit: 0,
    instance_ids: [],
    media_urls: [],
    links: [],
    sequence: [],
    auto_delete_seconds: 0,
    retry_count: 0,
    auto_stop_fail_percent: 0,
    ...defaultExtraBatchSettings(),
  });

  // Batch khulte hi usi ke maan bharo — purane batch ke maan
  // naye par na chipkein.
  useEffect(() => {
    if (!batch) return;
    const merged = mergeBatchSettings(batch.settings, neutralSettings());
    setName(batch.name ?? '');
    setText(batch.messages?.[0] ?? '');
    setTyping(merged.typing_seconds);
    setDelayMin(merged.delay_min_seconds);
    setDelayMax(merged.delay_max_seconds);
    // baseSettings form ke maan hain; batch badalne par hi bharna hai.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [batch?.id]);

  const save = async () => {
    if (!batch) return;
    if (delayMax < delayMin) {
      message.warning(t('sf.need.delay'));
      return;
    }
    setSaving(true);
    try {
      const merged = mergeBatchSettings(batch.settings, neutralSettings());
      const settings = cleanExtraBatchSettings({
        ...merged,
        typing_seconds: typing,
        delay_min_seconds: delayMin,
        delay_max_seconds: delayMax,
      });
      const messages = text.trim()
        ? [text.trim(), ...(batch.messages ?? []).slice(1)]
        : batch.messages;
      const updated = await batchApi.update(apiKey, batch.id, {
        name: name.trim() || undefined,
        messages,
        settings,
      });
      message.success(t('sf.edit.saved'));
      onSaved(updated && updated.id ? updated : batch);
      onClose();
    } catch (e) {
      const codeKey = serverCodeKey((e as ApiError)?.code);
      if (codeKey) message.error(t(codeKey));
      else if (e instanceof Error && e.message) {
        const k = serverErrorKey(e.message);
        message.error(k ? t(k) : e.message);
      } else message.error(t('sf.edit.failed'));
    } finally {
      setSaving(false);
    }
  };

  const numberRow = (
    id: string,
    label: MessageKey,
    value: number,
    setValue: (v: number) => void,
    max: number,
  ) => (
    <Field id={id} label={t(label)}>
      <InputNumber
        id={id}
        value={value}
        min={0}
        max={max}
        disabled={readOnly}
        onChange={(v) =>
          setValue(typeof v === 'number' && Number.isFinite(v) ? v : 0)
        }
        style={{ width: '100%' }}
      />
    </Field>
  );

  return (
    <Modal
      title={batch ? t('sf.edit.title', { name: batch.name || batch.id }) : ''}
      open={batch !== null}
      onCancel={onClose}
      onOk={() => void save()}
      okText={t('sf.edit.save')}
      cancelText={t('common.cancel')}
      confirmLoading={saving}
      okButtonProps={{ disabled: readOnly }}
      width="min(560px, calc(100vw - 32px))"
    >
      <Space direction="vertical" size={14} style={{ width: '100%' }}>
        <p style={{ margin: 0, fontSize: 13.5, lineHeight: 1.6, color: '#42565e' }}>{t('sf.edit.help')}</p>
        <Field id="sf-edit-name" label={t('sf.name.label')}>
          <Input
            id="sf-edit-name"
            value={name}
            disabled={readOnly}
            maxLength={120}
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
        <Field id="sf-edit-message" label={t('sf.edit.message')}>
          <Input.TextArea
            id="sf-edit-message"
            value={text}
            disabled={readOnly}
            autoSize={{ minRows: 3, maxRows: 8 }}
            onChange={(e) => setText(e.target.value)}
          />
        </Field>
        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))',
            gap: 14,
          }}
        >
          {numberRow('sf-edit-typing', 'sf.settings.typing', typing, setTyping, 60)}
          {numberRow('sf-edit-delay-min', 'sf.settings.delayMin', delayMin, setDelayMin, 3600)}
          {numberRow('sf-edit-delay-max', 'sf.settings.delayMax', delayMax, setDelayMax, 3600)}
        </div>
      </Space>
    </Modal>
  );
}
