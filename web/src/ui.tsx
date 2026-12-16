import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react';
import { App, Avatar, Button, Modal, Slider, Tag, Tooltip, Typography } from 'antd';
import { ArrowLeftOutlined, CameraOutlined, DeleteOutlined, LockOutlined, PictureOutlined, WarningOutlined } from '@ant-design/icons';
import { api, type InstanceState, type ProfilePhotoResult } from './api';
import { serverErrorKey, useI18n, type MessageKey } from './i18n';

export { MenuLabel, OptionLabel } from './brand';

// Dashboard ke saanjha niyam — ek jagah, taaki har page ek jaisa
// bartav kare: phone/desktop ki seema, table pagination, sthiti
// tag aur form label.

// Ek hi breakpoint: 992px se neeche phone/tablet roop (sidebar
// band, upar menu, card suchi), upar desktop roop. Pehle sidebar
// lg par band hota tha aur menu md par aata tha — beech ki
// chaudaai (768–991px) par navigation gayab ho jata tha.
export function useIsPhone(): boolean {
  // Pehla jawab matchMedia se turant — Grid.useBreakpoint pehle
  // frame me khaali hota tha, isliye refresh par ek pal phone/
  // desktop roop badal-badal kar layout hilta tha (sidebar jhalak).
  const [isPhone, setIsPhone] = useState(
    () => !window.matchMedia('(min-width: 992px)').matches,
  );
  useEffect(() => {
    const mq = window.matchMedia('(min-width: 992px)');
    const onChange = () => setIsPhone(!mq.matches);
    onChange();
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, []);
  return isPhone;
}

// Pagination ka ek niyam har table par: 10 kataar, ek hi page ho
// to pagination chhupa rahe.
export const TABLE_PAGINATION = {
  pageSize: 10,
  hideOnSinglePage: true,
  showSizeChanger: false,
} as const;

// Sthiti tag — Instances aur Admin dono yahi istemal karte hain,
// taaki ek hi sthiti do jagah do rang me na dikhe.
export const stateTag: Record<InstanceState, { color: string; label: MessageKey }> = {
  created: { color: 'default', label: 'state.created' },
  'link-pending': { color: 'gold', label: 'state.linkPending' },
  connected: { color: 'success', label: 'state.connected' },
  disconnected: { color: 'default', label: 'state.disconnected' },
  restricted: { color: 'orange', label: 'state.restricted' },
  'logged-out': { color: 'error', label: 'state.loggedOut' },
  closed: { color: 'default', label: 'state.closed' },
};

// Sthiti har jagah ek roop me: rang wala bindu + shabd.
// Gola badge nahi banta — .ant-tag ka dabba styles.css me
// band hai, rang ka matlab bana rehta hai.
export function StatusTag({
  color,
  children,
}: {
  color?: string;
  children: ReactNode;
}) {
  return (
    <Tag color={color} className="wx-state-tag">
      <span className="wx-state-dot" />
      {children}
    </Tag>
  );
}

export function StateTag({ state, detail }: { state: InstanceState; detail?: string }) {
  const { t } = useI18n();
  const tag = stateTag[state] ?? { color: 'default', label: undefined };
  const node = (
    <StatusTag color={tag.color}>{tag.label ? t(tag.label) : state}</StatusTag>
  );
  return detail ? <Tooltip title={detail}>{node}</Tooltip> : node;
}

// Plan ka naam sahi roop me — 'starter' nahi, 'Starter'.
export function planDisplayName(plan: string, plans?: { id: string; name: string }[]): string {
  const found = plans?.find((p) => p.id === plan);
  if (found) return found.name;
  return plan ? plan.charAt(0).toUpperCase() + plan.slice(1) : plan;
}

// Form label jo asal me apne field se juda ho (htmlFor/id) —
// screen reader aur label par click dono kaam karte hain.
export function Field({
  id,
  label,
  children,
  className,
}: {
  id: string;
  label: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={className ? `wx-field ${className}` : 'wx-field'}>
      <label className="wx-field-label" htmlFor={id}>
        {label}
      </label>
      {children}
    </div>
  );
}

// Gopniya / uncha-jokhim nishan — laal rang,
// par poora bhara laal dabba nahi: halka laal prishth, laal
// kinara, laal shabd. Gopniya = taala, jokhim = chetaavni.
export function RiskTag({ kind }: { kind: 'confidential' | 'highRisk' }) {
  const { t } = useI18n();
  return (
    <span className="wx-risk-tag">
      {kind === 'confidential' ? <LockOutlined /> : <WarningOutlined />}
      {t(kind === 'confidential' ? 'risk.confidential' : 'risk.highRisk')}
    </span>
  );
}

// Lambi ID — mono akshar, ek kataar, aage ke akshar kate hue,
// poori ID hover par aur copy button se milti hai.
export function IdText({ id, maxWidth = 210 }: { id: string; maxWidth?: number }) {
  return (
    <Typography.Text
      type="secondary"
      copyable
      ellipsis={{ tooltip: id }}
      className="wx-id"
      style={{ maxWidth }}
    >
      {id}
    </Typography.Text>
  );
}

// --- Profile photo avatar ---
//
// Avatar par tap karne se photo badalne ka modal khulta hai:
// photo chuno, gol kataav me kheench-kar jagah theek karo, zoom
// karo, save karo. Photo na ho to akshar wala avatar pehle jaisa.
// Wahi photo har jagah dikhe isliye object URL cache me rehta
// hai — instance card, Special Features patti aur Virtual
// WhatsApp patti ek hi photo baantte hain, baar-baar download
// nahi hota. Badlav par cache ka purana roop hat jaata hai.

const photoUrlCache = new Map<string, string>();

export function ProfilePhotoAvatar({
  cacheKey,
  name,
  size = 38,
  connected,
  hasPhoto,
  photoVersion,
  editable,
  loadPhoto,
  uploadPhoto,
  removePhoto,
  onChanged,
}: {
  cacheKey: string;
  name: string;
  size?: number;
  connected?: boolean;
  hasPhoto: boolean;
  photoVersion?: string | null;
  editable?: boolean;
  loadPhoto: () => Promise<Blob | null>;
  uploadPhoto: (file: File) => Promise<ProfilePhotoResult>;
  removePhoto: () => Promise<ProfilePhotoResult>;
  onChanged?: (result: ProfilePhotoResult) => void;
}) {
  const { t } = useI18n();
  const { message } = App.useApp();
  const [has, setHas] = useState(hasPhoto);
  const [version, setVersion] = useState(photoVersion ?? '');
  const [src, setSrc] = useState('');
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [chosen, setChosen] = useState<{ url: string; w: number; h: number } | null>(null);
  const [zoom, setZoom] = useState(1);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  const fileRef = useRef<HTMLInputElement>(null);
  const imgRef = useRef<HTMLImageElement>(null);
  const dragRef = useRef<{ px: number; py: number; ox: number; oy: number } | null>(null);
  const loadRef = useRef(loadPhoto);
  loadRef.current = loadPhoto;

  // Bahar se photo badli ho (suchi taaza hui) to yahan bhi badle.
  useEffect(() => {
    setHas(hasPhoto);
    setVersion(photoVersion ?? '');
  }, [hasPhoto, photoVersion]);

  useEffect(() => {
    if (!has) {
      setSrc('');
      return;
    }
    const key = `${cacheKey}:${version}`;
    const cached = photoUrlCache.get(key);
    if (cached) {
      setSrc(cached);
      return;
    }
    let alive = true;
    loadRef
      .current()
      .then((blob) => {
        if (!alive || !blob) return;
        const url = URL.createObjectURL(blob);
        photoUrlCache.set(key, url);
        setSrc(url);
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [cacheKey, has, version]);

  const BOX = 260;
  const scale = chosen ? Math.max(BOX / chosen.w, BOX / chosen.h) * zoom : 1;
  const clampOffset = (o: { x: number; y: number }, z: number) => {
    if (!chosen) return o;
    const sc = Math.max(BOX / chosen.w, BOX / chosen.h) * z;
    const maxX = Math.max(0, (chosen.w * sc - BOX) / 2);
    const maxY = Math.max(0, (chosen.h * sc - BOX) / 2);
    return {
      x: Math.min(maxX, Math.max(-maxX, o.x)),
      y: Math.min(maxY, Math.max(-maxY, o.y)),
    };
  };

  const onPick = (file: File | undefined) => {
    if (!file) return;
    if (file.type !== 'image/jpeg' && file.type !== 'image/png') {
      message.warning(t('photo.badType'));
      return;
    }
    if (file.size > 8 * 1024 * 1024) {
      message.warning(t('photo.tooBig'));
      return;
    }
    const url = URL.createObjectURL(file);
    const img = new Image();
    img.onload = () => {
      setChosen({ url, w: img.naturalWidth, h: img.naturalHeight });
      setZoom(1);
      setOffset({ x: 0, y: 0 });
    };
    img.onerror = () => {
      URL.revokeObjectURL(url);
      message.warning(t('photo.badType'));
    };
    img.src = url;
  };

  const closeModal = () => {
    if (chosen) URL.revokeObjectURL(chosen.url);
    setChosen(null);
    setOpen(false);
  };

  const applyResult = (result: ProfilePhotoResult, localUrl?: string) => {
    // Purane cache roop hatao taaki har jagah nayi photo dikhe.
    for (const key of [...photoUrlCache.keys()]) {
      if (key.startsWith(`${cacheKey}:`)) {
        URL.revokeObjectURL(photoUrlCache.get(key)!);
        photoUrlCache.delete(key);
      }
    }
    const nextVersion = result.profile_photo_updated_at ?? '';
    if (result.has_profile_photo && localUrl) {
      photoUrlCache.set(`${cacheKey}:${nextVersion}`, localUrl);
      setSrc(localUrl);
    } else if (!result.has_profile_photo) {
      setSrc('');
    }
    setHas(result.has_profile_photo);
    setVersion(nextVersion);
    onChanged?.(result);
  };

  const onSave = async () => {
    if (!chosen || !imgRef.current) return;
    setBusy(true);
    try {
      // Gol kataav wala hissa 512x512 JPEG bankar jaata hai;
      // server bhi wahi naap pakka karta hai.
      const side = BOX / scale;
      const sx = chosen.w / 2 - side / 2 - offset.x / scale;
      const sy = chosen.h / 2 - side / 2 - offset.y / scale;
      const canvas = document.createElement('canvas');
      canvas.width = 512;
      canvas.height = 512;
      const ctx2d = canvas.getContext('2d');
      if (!ctx2d) throw new Error(t('photo.failed'));
      ctx2d.drawImage(imgRef.current, sx, sy, side, side, 0, 0, 512, 512);
      const blob = await new Promise<Blob | null>((resolve) =>
        canvas.toBlob(resolve, 'image/jpeg', 0.9),
      );
      if (!blob) throw new Error(t('photo.failed'));
      const result = await uploadPhoto(
        new File([blob], 'profile-photo.jpg', { type: 'image/jpeg' }),
      );
      applyResult(result, URL.createObjectURL(blob));
      message.success(t('photo.saved'));
      closeModal();
    } catch (e) {
      const k = e instanceof Error ? serverErrorKey(e.message) : null;
      message.error(k ? t(k) : e instanceof Error ? e.message : t('photo.failed'));
    } finally {
      setBusy(false);
    }
  };

  const onRemove = async () => {
    setBusy(true);
    try {
      const result = await removePhoto();
      applyResult(result);
      message.success(t('photo.removed'));
      closeModal();
    } catch (e) {
      const k = e instanceof Error ? serverErrorKey(e.message) : null;
      message.error(k ? t(k) : e instanceof Error ? e.message : t('photo.failed'));
    } finally {
      setBusy(false);
    }
  };

  const onDragStart = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!chosen) return;
    dragRef.current = { px: e.clientX, py: e.clientY, ox: offset.x, oy: offset.y };
    e.currentTarget.setPointerCapture(e.pointerId);
  };
  const onDragMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const drag = dragRef.current;
    if (!drag) return;
    setOffset(
      clampOffset(
        { x: drag.ox + (e.clientX - drag.px), y: drag.oy + (e.clientY - drag.py) },
        zoom,
      ),
    );
  };

  const avatar = (
    <Avatar
      size={size}
      src={src || undefined}
      className={connected ? 'wx-instance-avatar is-connected' : 'wx-instance-avatar'}
    >
      {(name || 'W').trim().charAt(0).toUpperCase()}
    </Avatar>
  );

  return (
    <>
      {editable ? (
        <button
          type="button"
          className="wx-photo-avatar-btn"
          aria-label={t('photo.change')}
          title={t('photo.change')}
          onClick={() => setOpen(true)}
        >
          {avatar}
          <span className="wx-photo-avatar-badge">
            <CameraOutlined />
          </span>
        </button>
      ) : (
        avatar
      )}
      <Modal
        title={t('photo.title')}
        open={open}
        onCancel={closeModal}
        width="min(420px, calc(100vw - 32px))"
        destroyOnClose
        footer={
          <div className="wx-photo-modal-footer">
            {has ? (
              <Button danger icon={<DeleteOutlined />} loading={busy} onClick={() => void onRemove()}>
                {t('photo.remove')}
              </Button>
            ) : (
              <span />
            )}
            <span className="wx-photo-modal-actions">
              <Button onClick={closeModal}>{t('common.cancel')}</Button>
              <Button
                type="primary"
                loading={busy}
                disabled={!chosen}
                onClick={() => void onSave()}
              >
                {t('photo.save')}
              </Button>
            </span>
          </div>
        }
      >
        <p className="wx-photo-help">{t('photo.help')}</p>
        <div
          className="wx-photo-crop"
          style={{ width: BOX, height: BOX }}
          onPointerDown={onDragStart}
          onPointerMove={onDragMove}
          onPointerUp={() => {
            dragRef.current = null;
          }}
          onPointerCancel={() => {
            dragRef.current = null;
          }}
        >
          {chosen ? (
            <img
              ref={imgRef}
              src={chosen.url}
              alt=""
              draggable={false}
              style={{
                width: chosen.w * scale,
                height: chosen.h * scale,
                transform: `translate(calc(-50% + ${offset.x}px), calc(-50% + ${offset.y}px))`,
              }}
            />
          ) : src ? (
            <img src={src} alt="" draggable={false} className="wx-photo-crop-current" />
          ) : (
            <div className="wx-photo-crop-empty">
              {(name || 'W').trim().charAt(0).toUpperCase()}
            </div>
          )}
          <div className="wx-photo-crop-mask" />
        </div>
        {chosen && <p className="wx-photo-hint">{t('photo.dragHint')}</p>}
        {chosen && (
          <div className="wx-photo-zoom">
            <span>{t('photo.zoom')}</span>
            <Slider
              min={1}
              max={3}
              step={0.01}
              value={zoom}
              onChange={(z) => {
                setZoom(z);
                setOffset((o) => clampOffset(o, z));
              }}
            />
          </div>
        )}
        <Button
          icon={<PictureOutlined />}
          onClick={() => fileRef.current?.click()}
          style={{ width: '100%' }}
        >
          {t('photo.choose')}
        </Button>
        <input
          ref={fileRef}
          type="file"
          accept="image/jpeg,image/png"
          hidden
          onChange={(e) => {
            onPick(e.target.files?.[0]);
            e.target.value = '';
          }}
        />
      </Modal>
    </>
  );
}

// Instance sandarbh patti — Special Features / Virtual WhatsApp
// dono par ek jaisi: chhota saaf back button, avatar, naam,
// number (kata nahi, agli pankti par ja sakta hai), sthiti.
export function InstanceBar({
  backLabel,
  onBack,
  name,
  phone,
  state,
  detail,
  icon,
  apiKey,
  instanceId,
  hasProfilePhoto,
  profilePhotoUpdatedAt,
  readOnly,
}: {
  backLabel: string;
  onBack: () => void;
  name: string;
  phone?: string | null;
  state: InstanceState;
  detail?: string;
  icon?: ReactNode;
  // Profile photo ke liye — apiKey/instanceId hon to avatar par
  // tap karke photo badal sakti hai (readOnly par nahi).
  apiKey?: string;
  instanceId?: string;
  hasProfilePhoto?: boolean;
  profilePhotoUpdatedAt?: string | null;
  readOnly?: boolean;
}) {
  return (
    <div className="wx-instance-bar">
      <Button
        className="wx-instance-back"
        icon={<ArrowLeftOutlined />}
        onClick={onBack}
        aria-label={backLabel}
      >
        <span className="wx-instance-back-label">{backLabel}</span>
      </Button>
      {apiKey && instanceId ? (
        <ProfilePhotoAvatar
          cacheKey={`instance:${instanceId}`}
          name={name}
          size={38}
          connected={state === 'connected'}
          hasPhoto={!!hasProfilePhoto}
          photoVersion={profilePhotoUpdatedAt}
          editable={!readOnly}
          loadPhoto={() => api.fetchInstanceProfilePhoto(apiKey, instanceId)}
          uploadPhoto={(file) => api.uploadInstanceProfilePhoto(apiKey, instanceId, file)}
          removePhoto={() => api.removeInstanceProfilePhoto(apiKey, instanceId)}
        />
      ) : (
        <Avatar
          size={38}
          className={state === 'connected' ? 'wx-instance-avatar is-connected' : 'wx-instance-avatar'}
        >
          {(name || 'W').trim().charAt(0).toUpperCase()}
        </Avatar>
      )}
      <div className="wx-instance-main">
        <div className="wx-instance-name">
          {icon}
          <span>{name}</span>
        </div>
        {phone && <div className="wx-instance-phone">{phone}</div>}
      </div>
      <StateTag state={state} detail={detail} />
    </div>
  );
}
