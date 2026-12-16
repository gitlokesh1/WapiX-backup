import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  App,
  Button,
  Card,
  Drawer,
  Dropdown,
  Input,
  Modal,
  QRCode,
  Radio,
  Select,
  Skeleton,
  Space,
  Spin,
  Table,
  Typography,
  Upload,
} from 'antd';
import {
  DeleteOutlined,
  DisconnectOutlined,
  EditOutlined,
  EllipsisOutlined,
  LinkOutlined,
  LogoutOutlined,
  MessageOutlined,
  PictureOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SafetyCertificateOutlined,
  TeamOutlined,
  ThunderboltOutlined,
  UploadOutlined,
} from '@ant-design/icons';
import {
  api,
  billingApi,
  checkpointApi,
  type BillingMe,
  type Group,
  type Instance,
  type InstanceState,
  type LinkResult,
  type MediaType,
} from '../api';
import { serverErrorKey, useI18n, type MessageKey, type Translate } from '../i18n';
import {
  Field,
  IdText,
  StateTag,
  TABLE_PAGINATION,
  planDisplayName,
  stateTag,
  useIsPhone,
  ProfilePhotoAvatar,
} from '../ui';

// Instance list — har instance ek number ka slot hai. Sthiti ke saath
// reason bhi dikhta hai (restriction lage to khulne ka samay), taaki
// customer andhere me na rahe. (docs/architecture.md, Section 3.7)

// Aakhri disconnect ka reason + samay — sirf tab jab sthiti connected
// na ho; connected par ye purana shor nahi dikhana. (Charan 5)
function lastDisconnectLine(
  inst: Instance,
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

export default function InstancesPage({
  apiKey,
  readOnly,
  onOpenVirtualWhatsApp,
  onOpenSpecialFeatures,
}: {
  apiKey: string;
  // Admin ka read-only view-as — photo badlav band rahega.
  readOnly?: boolean;
  onOpenVirtualWhatsApp: (inst: Instance) => void;
  onOpenSpecialFeatures: (inst: Instance) => void;
}) {
  const { t, formatDateTime } = useI18n();

  // Server ke billing error ke shuru me machine-code aata hai
  // ("[instance_limit_reached] ...") — use pehchankar sandesh
  // apni bhasha me dikhao; baaki error server ke sandesh jaise hi.
  const errText = (e: unknown, fallback: MessageKey): string => {
    if (e instanceof Error) {
      const k = serverErrorKey(e.message);
      return k ? t(k) : e.message;
    }
    return t(fallback);
  };
  const { message } = App.useApp();
  const isPhone = useIsPhone();
  const [instances, setInstances] = useState<Instance[]>([]);
  const [billing, setBilling] = useState<BillingMe | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [search, setSearch] = useState('');

  // Naya instance modal
  const [createOpen, setCreateOpen] = useState(false);
  const [createName, setCreateName] = useState('');
  const [creating, setCreating] = useState(false);

  // Naam badlaav modal + disconnect/restart ki vyast sthiti
  const [renameTarget, setRenameTarget] = useState<Instance | null>(null);
  const [renameName, setRenameName] = useState('');
  const [renaming, setRenaming] = useState(false);
  const [actionBusy, setActionBusy] = useState<string>('');

  // Link modal
  const [linkTarget, setLinkTarget] = useState<Instance | null>(null);
  const [linkPhone, setLinkPhone] = useState('');
  const [linkResult, setLinkResult] = useState<LinkResult | null>(null);
  const [linking, setLinking] = useState(false);
  const [linkState, setLinkState] = useState<InstanceState | null>(null);
  const [linkMadeAt, setLinkMadeAt] = useState<number | null>(null);
  const [nowTick, setNowTick] = useState(() => Date.now());
  const pollRef = useRef<number | null>(null);

  // Media bhejna modal
  const [mediaTarget, setMediaTarget] = useState<Instance | null>(null);
  const [mediaTo, setMediaTo] = useState('');
  const [mediaType, setMediaType] = useState<MediaType>('image');
  const [mediaSource, setMediaSource] = useState<'url' | 'file'>('url');
  const [mediaUrl, setMediaUrl] = useState('');
  const [mediaFile, setMediaFile] = useState<File | null>(null);
  const [mediaCaption, setMediaCaption] = useState('');
  const [sendingMedia, setSendingMedia] = useState(false);

  // Checkpoint modal (session backup export/import, Charan 5)
  const [checkpointTarget, setCheckpointTarget] = useState<Instance | null>(null);
  const [checkpointMode, setCheckpointMode] = useState<'export' | 'import'>('export');
  const [checkpointPass, setCheckpointPass] = useState('');
  const [checkpointFile, setCheckpointFile] = useState<File | null>(null);
  const [checkpointBusy, setCheckpointBusy] = useState(false);

  // Group drawer
  const [groupTarget, setGroupTarget] = useState<Instance | null>(null);
  const [groups, setGroups] = useState<Group[]>([]);
  const [groupsLoading, setGroupsLoading] = useState(false);
  const [newGroupName, setNewGroupName] = useState('');
  const [newGroupMembers, setNewGroupMembers] = useState('');
  const [creatingGroup, setCreatingGroup] = useState(false);

  const refresh = useCallback(async () => {
    if (!apiKey) {
      setInstances([]);
      setBilling(null);
      return;
    }
    setLoading(true);
    try {
      setInstances(await api.listInstances(apiKey));
      setLoadError('');
      // Plan ki jaankari alag se — na mile to instance suchi na ruke.
      billingApi.me(apiKey).then(setBilling).catch(() => setBilling(null));
    } catch (e) {
      // Galti ko khaali suchi mat dikhao — alag sthiti hai.
      setLoadError(e instanceof Error ? e.message : t('inst.listFailed'));
    } finally {
      setLoading(false);
    }
  }, [apiKey, message, t]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const stopPolling = useCallback(() => {
    if (pollRef.current !== null) {
      window.clearInterval(pollRef.current);
      pollRef.current = null;
    }
  }, []);

  useEffect(() => stopPolling, [stopPolling]);

  // QR/pairing code ki umar dikhane ke liye har second ghadi.
  useEffect(() => {
    if (linkMadeAt === null) return;
    const id = window.setInterval(() => setNowTick(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [linkMadeAt]);

  const closeLinkModal = () => {
    stopPolling();
    setLinkTarget(null);
    setLinkResult(null);
    setLinkMadeAt(null);
    setLinkPhone('');
    setLinkState(null);
    void refresh();
  };

  // Link modal khula ho to har 3 second me sthiti jaancho; connected
  // hote hi safalta dikhao aur suchi taaza karo.
  const startPolling = (instanceId: string) => {
    stopPolling();
    pollRef.current = window.setInterval(() => {
      api
        .getInstance(apiKey, instanceId)
        .then((inst) => {
          setLinkState(inst.state);
          if (inst.state === 'connected') {
            stopPolling();
            message.success(t('inst.linkedSuccess'));
            void refresh();
          }
        })
        .catch(() => {
          // Ek poll fail ho to chup raho, agla poll phir koshish karega.
        });
    }, 3000);
  };

  const openLinkModal = (inst: Instance) => {
    setLinkTarget(inst);
    setLinkPhone('');
    setLinkResult(null);
    setLinkState(inst.state);
  };

  const startLink = async () => {
    if (!linkTarget) return;
    setLinking(true);
    try {
      const res = await api.linkInstance(apiKey, linkTarget.id, linkPhone.trim());
      setLinkResult(res);
      setLinkMadeAt(Date.now());
      setNowTick(Date.now());
      setLinkState(res.state);
      startPolling(linkTarget.id);
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.linkStartFailed'));
    } finally {
      setLinking(false);
    }
  };

  const createInstance = async () => {
    setCreating(true);
    try {
      await api.createInstance(apiKey, createName.trim() || 'Instance');
      message.success(t('inst.created'));
      setCreateOpen(false);
      setCreateName('');
      await refresh();
    } catch (e) {
      message.error(errText(e, 'inst.createFailed'));
    } finally {
      setCreating(false);
    }
  };

  const logout = async (inst: Instance) => {
    try {
      await api.logoutInstance(apiKey, inst.id);
      message.success(t('inst.logoutSuccess'));
      await refresh();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.logoutFailed'));
    }
  };

  const openRename = (inst: Instance) => {
    setRenameTarget(inst);
    setRenameName(inst.name || '');
  };

  const rename = async () => {
    if (!renameTarget) return;
    const name = renameName.trim();
    if (!name) {
      message.error(t('inst.rename.empty'));
      return;
    }
    setRenaming(true);
    try {
      await api.renameInstance(apiKey, renameTarget.id, name);
      message.success(t('inst.rename.done'));
      setRenameTarget(null);
      await refresh();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.rename.failed'));
    } finally {
      setRenaming(false);
    }
  };

  // Disconnect = khaali connection band (login bacha rehta hai);
  // restart = connection dobara chalao. Dono ke baad suchi taaza.
  const disconnect = async (inst: Instance) => {
    setActionBusy(`disconnect:${inst.id}`);
    try {
      await api.disconnectInstance(apiKey, inst.id);
      message.success(t('inst.disconnectedDone'));
      await refresh();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.disconnectFailed'));
    } finally {
      setActionBusy('');
    }
  };

  const restart = async (inst: Instance) => {
    setActionBusy(`restart:${inst.id}`);
    try {
      await api.restartInstance(apiKey, inst.id);
      message.success(t('inst.restartedDone'));
      await refresh();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.restartFailed'));
    } finally {
      setActionBusy('');
    }
  };

  const openMediaModal = (inst: Instance) => {
    setMediaTarget(inst);
    setMediaTo('');
    setMediaType('image');
    setMediaSource('url');
    setMediaUrl('');
    setMediaFile(null);
    setMediaCaption('');
  };

  const sendMedia = async () => {
    if (!mediaTarget) return;
    if (!mediaTo.trim()) {
      message.error(t('inst.mediaRecipientRequired'));
      return;
    }
    setSendingMedia(true);
    try {
      const res =
        mediaSource === 'url'
          ? await api.sendMediaUrl(apiKey, mediaTarget.id, {
              to: mediaTo.trim(),
              type: mediaType,
              url: mediaUrl.trim(),
              caption: mediaCaption.trim() || undefined,
            })
          : await api.sendMediaFile(apiKey, mediaTarget.id, {
              to: mediaTo.trim(),
              type: mediaType,
              caption: mediaCaption.trim() || undefined,
              file: mediaFile as File,
            });
      message.success(t('inst.mediaQueued', { id: res.message_id }));
      setMediaTarget(null);
    } catch (e) {
      message.error(errText(e, 'inst.mediaFailed'));
    } finally {
      setSendingMedia(false);
    }
  };

  const openGroups = async (inst: Instance) => {
    setGroupTarget(inst);
    setGroups([]);
    setNewGroupName('');
    setNewGroupMembers('');
    setGroupsLoading(true);
    try {
      setGroups(await api.listGroups(apiKey, inst.id));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.groupsFailed'));
    } finally {
      setGroupsLoading(false);
    }
  };

  const createGroup = async () => {
    if (!groupTarget) return;
    const participants = newGroupMembers
      .split(/[\s,]+/)
      .map((p) => p.trim())
      .filter(Boolean);
    setCreatingGroup(true);
    try {
      const group = await api.createGroup(apiKey, groupTarget.id, newGroupName.trim(), participants);
      message.success(t('inst.groupCreated', { name: group.name }));
      setNewGroupName('');
      setNewGroupMembers('');
      setGroups(await api.listGroups(apiKey, groupTarget.id));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.groupCreateFailed'));
    } finally {
      setCreatingGroup(false);
    }
  };

  const copyInviteLink = async (group: Group) => {
    if (!groupTarget) return;
    try {
      const res = await api.groupInviteLink(apiKey, groupTarget.id, group.id);
      await navigator.clipboard.writeText(res.invite_link);
      message.success(t('inst.inviteCopied'));
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.inviteFailed'));
    }
  };

  const openCheckpoint = (inst: Instance) => {
    setCheckpointTarget(inst);
    setCheckpointMode(inst.ad_jid ? 'export' : 'import');
    setCheckpointPass('');
    setCheckpointFile(null);
  };

  const runCheckpoint = async () => {
    if (!checkpointTarget) return;
    if (checkpointPass.length < 12) {
      message.error(t('inst.passphraseMin'));
      return;
    }
    setCheckpointBusy(true);
    try {
      if (checkpointMode === 'export') {
        const res = await checkpointApi.export(apiKey, checkpointTarget.id, checkpointPass);
        // data band envelope JSON ka base64 hai — decode karke file download.
        const bytes = Uint8Array.from(atob(res.data), (c) => c.charCodeAt(0));
        const url = URL.createObjectURL(new Blob([bytes], { type: 'application/json' }));
        const a = document.createElement('a');
        a.href = url;
        a.download = res.filename;
        a.click();
        URL.revokeObjectURL(url);
        message.success(t('inst.checkpointDownloaded'));
      } else {
        if (!checkpointFile) {
          message.error(t('inst.checkpointChooseFile'));
          return;
        }
        const buf = new Uint8Array(await checkpointFile.arrayBuffer());
        let bin = '';
        buf.forEach((b) => {
          bin += String.fromCharCode(b);
        });
        await checkpointApi.import(apiKey, checkpointTarget.id, checkpointPass, btoa(bin));
        message.success(t('inst.checkpointImported'));
        await refresh();
      }
      setCheckpointTarget(null);
      setCheckpointPass('');
      setCheckpointFile(null);
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.checkpointFailed'));
    } finally {
      setCheckpointBusy(false);
    }
  };

  const remove = async (inst: Instance) => {
    try {
      await api.deleteInstance(apiKey, inst.id);
      message.success(t('inst.closed'));
      await refresh();
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('inst.closeFailed'));
    }
  };

  // Har instance ke action — desktop table me 1 mukhya button +
  // ⋮ menu (kataar saaf rahe), phone card me sab button saamne
  // (ungli ke liye aasan).
  const confirmLogout = (inst: Instance) =>
    Modal.confirm({
      title: t('inst.logoutConfirmTitle'),
      content: t('inst.logoutConfirmDesc'),
      okText: t('common.logout'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => void logout(inst),
    });
  const confirmDisconnect = (inst: Instance) =>
    Modal.confirm({
      title: t('inst.disconnectConfirmTitle'),
      content: t('inst.disconnectConfirmDesc'),
      okText: t('inst.disconnectOk'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => void disconnect(inst),
    });
  const confirmRestart = (inst: Instance) =>
    Modal.confirm({
      title: t('inst.restartConfirmTitle'),
      content: t('inst.restartConfirmDesc'),
      okText: t('inst.restartOk'),
      cancelText: t('common.cancel'),
      onOk: () => void restart(inst),
    });
  const confirmDelete = (inst: Instance) =>
    Modal.confirm({
      title: t('inst.closeConfirmTitle'),
      content: t('inst.closeConfirmDesc'),
      okText: t('inst.deleteInstanceBtn'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () => void remove(inst),
    });

  const renderActions = (inst: Instance, compact = false) => {
    const primary =
      inst.state === 'connected' ? (
        <Button
          size="small"
          type="primary"
          icon={<PictureOutlined />}
          onClick={() => openMediaModal(inst)}
        >
          {t('inst.sendMedia')}
        </Button>
      ) : (
        <Button
          size="small"
          type="primary"
          icon={<LinkOutlined />}
          onClick={() => openLinkModal(inst)}
        >
          {t('inst.linkNumber')}
        </Button>
      );
    const canLogout =
      inst.state === 'connected' ||
      inst.state === 'disconnected' ||
      inst.state === 'restricted';
    // Disconnect tabhi jab connection asal me chalu ho sakta ho;
    // restart tabhi jab session ho (link-pending me pairing
    // bigad sakti hai, isliye wahan band).
    const canDisconnect =
      inst.state === 'connected' ||
      inst.state === 'restricted' ||
      inst.state === 'link-pending';
    const canRestart =
      inst.state === 'connected' ||
      inst.state === 'disconnected' ||
      inst.state === 'restricted';
    const busy = actionBusy.endsWith(`:${inst.id}`);
    if (compact) {
      return (
        <Space size={6}>
          {primary}
          <Dropdown
            trigger={['click']}
            menu={{
              items: [
                {
                  key: 'rename',
                  icon: <EditOutlined />,
                  label: t('inst.rename'),
                  disabled: inst.state === 'closed',
                  onClick: () => openRename(inst),
                },
                ...(inst.state === 'connected'
                  ? [
                      {
                        key: 'groups',
                        icon: <TeamOutlined />,
                        label: t('common.group'),
                        onClick: () => void openGroups(inst),
                      },
                    ]
                  : []),
                {
                  key: 'checkpoint',
                  icon: <SafetyCertificateOutlined />,
                  label: t('inst.checkpoint'),
                  onClick: () => openCheckpoint(inst),
                },
                ...(canDisconnect
                  ? [
                      {
                        key: 'disconnect',
                  danger: true,
                  icon: <DisconnectOutlined />,
                        label: t('inst.disconnect'),
                        disabled: busy,
                        onClick: () => confirmDisconnect(inst),
                      },
                    ]
                  : []),
                ...(canRestart
                  ? [
                      {
                        key: 'restart',
                        icon: <ReloadOutlined />,
                        label: t('inst.restart'),
                        disabled: busy,
                        onClick: () => confirmRestart(inst),
                      },
                    ]
                  : []),
                ...(canLogout
                  ? [
                      {
                        key: 'logout',
                  danger: true,
                  icon: <LogoutOutlined />,
                        label: t('common.logout'),
                        onClick: () => confirmLogout(inst),
                      },
                    ]
                  : []),
                {
                  key: 'virtual-whatsapp',
                  icon: <MessageOutlined />,
                  label: t('inst.virtualWhatsApp'),
                  onClick: () => onOpenVirtualWhatsApp(inst),
                },
                {
                  key: 'special-features',
                  icon: <ThunderboltOutlined />,
                  label: t('inst.specialFeatures'),
                  onClick: () => onOpenSpecialFeatures(inst),
                },
                { type: 'divider' as const },
                {
                  key: 'delete',
                  danger: true,
                  icon: <DeleteOutlined />,
                  label: t('inst.deleteInstanceBtn'),
                  onClick: () => confirmDelete(inst),
                },
              ],
            }}
          >
            <Button size="small" icon={<EllipsisOutlined />} aria-label={t('common.moreActions')} />
          </Dropdown>
        </Space>
      );
    }
    // Phone card: teen mukhya kaam saamne (primary, Virtual
    // WhatsApp, Special Features), baaki sab ⋮ me — bheed nahi.
    return (
      <Space wrap size={8}>
        {primary}
        <Button
          size="small"
          icon={<MessageOutlined />}
          onClick={() => onOpenVirtualWhatsApp(inst)}
        >
          {t('inst.virtualWhatsApp')}
        </Button>
        <Button
          size="small"
          icon={<ThunderboltOutlined />}
          onClick={() => onOpenSpecialFeatures(inst)}
        >
          {t('inst.specialFeatures')}
        </Button>
        <Dropdown
          trigger={['click']}
          menu={{
            items: [
              {
                key: 'rename',
                icon: <EditOutlined />,
                label: t('inst.rename'),
                disabled: inst.state === 'closed',
                onClick: () => openRename(inst),
              },
              ...(inst.state === 'connected'
                ? [
                    {
                      key: 'groups',
                      icon: <TeamOutlined />,
                      label: t('common.group'),
                      onClick: () => void openGroups(inst),
                    },
                  ]
                : []),
              {
                key: 'checkpoint',
                icon: <SafetyCertificateOutlined />,
                label: t('inst.checkpoint'),
                onClick: () => openCheckpoint(inst),
              },
              ...(canDisconnect
                ? [
                    {
                      key: 'disconnect',
              danger: true,
              icon: <DisconnectOutlined />,
                      label: t('inst.disconnect'),
                      disabled: busy,
                      onClick: () => confirmDisconnect(inst),
                    },
                  ]
                : []),
              ...(canRestart
                ? [
                    {
                      key: 'restart',
                      icon: <ReloadOutlined />,
                      label: t('inst.restart'),
                      disabled: busy,
                      onClick: () => confirmRestart(inst),
                    },
                  ]
                : []),
              ...(canLogout
                ? [
                    {
                      key: 'logout',
              danger: true,
              icon: <LogoutOutlined />,
                      label: t('common.logout'),
                      onClick: () => confirmLogout(inst),
                    },
                  ]
                : []),
              { type: 'divider' as const },
              {
                key: 'delete',
                danger: true,
                icon: <DeleteOutlined />,
                label: t('inst.deleteInstanceBtn'),
                onClick: () => confirmDelete(inst),
              },
            ],
          }}
        >
          <Button size="small" icon={<EllipsisOutlined />} aria-label={t('common.moreActions')} />
        </Dropdown>
      </Space>
    );
  };

  // Khoj + saar — bade dashboardon ki tarah upar ek nazar me haal.
  const visible = instances.filter((inst) => {
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return (
      (inst.name || '').toLowerCase().includes(q) ||
      (inst.phone || '').includes(q) ||
      inst.id.toLowerCase().includes(q)
    );
  });
  const connectedCount = instances.filter((i) => i.state === 'connected').length;
  const restrictedCount = instances.filter((i) => i.state === 'restricted').length;
  const attentionCount = instances.filter(
    (i) => i.state === 'logged-out' || i.state === 'disconnected',
  ).length;

  // Avatar par tap = profile photo badlo. Photo
  // badle to suchi ki wahi kataar taaza ho jaati hai, taaki
  // Special Features / Virtual WhatsApp kholne par bhi nayi
  // photo hi jaye.
  const avatarNode = (inst: Instance) => (
    <ProfilePhotoAvatar
      cacheKey={`instance:${inst.id}`}
      name={inst.name || 'Instance'}
      size={34}
      connected={inst.state === 'connected'}
      hasPhoto={!!inst.has_profile_photo}
      photoVersion={inst.profile_photo_updated_at}
      editable={!readOnly && !!apiKey}
      loadPhoto={() => api.fetchInstanceProfilePhoto(apiKey, inst.id)}
      uploadPhoto={(file) => api.uploadInstanceProfilePhoto(apiKey, inst.id, file)}
      removePhoto={() => api.removeInstanceProfilePhoto(apiKey, inst.id)}
      onChanged={(result) =>
        setInstances((prev) =>
          prev.map((i) =>
            i.id === inst.id
              ? {
                  ...i,
                  has_profile_photo: result.has_profile_photo,
                  profile_photo_updated_at: result.profile_photo_updated_at,
                }
              : i,
          ),
        )
      }
    />
  );

  // Khaali, khoj-khaali aur galti — teen alag sthiti, teen alag
  // sandesh. Galti par "pehla instance banayein" nahi dikhana.
  const emptyNode =
    loadError && instances.length === 0 ? (
      <div className="wx-empty">
        <div className="wx-empty-title">{t('inst.loadErrorTitle')}</div>
        <p className="wx-empty-text">{loadError}</p>
        <Button icon={<ReloadOutlined />} onClick={() => void refresh()} loading={loading}>
          {t('common.retry')}
        </Button>
      </div>
    ) : instances.length > 0 && visible.length === 0 ? (
      <div className="wx-empty">
        <div className="wx-empty-title">{t('inst.searchEmptyTitle')}</div>
        <p className="wx-empty-text">{t('inst.searchEmptyText', { query: search.trim() })}</p>
        <Button onClick={() => setSearch('')}>{t('inst.clearSearch')}</Button>
      </div>
    ) : (
      <div className="wx-empty">
        <div className="wx-empty-title">{t('inst.emptyTitle')}</div>
        <p className="wx-empty-text">{t(isPhone ? 'inst.emptyText' : 'inst.emptyTextShort')}</p>
        <Button
          type="primary"
          icon={<PlusOutlined />}
          disabled={!apiKey}
          onClick={() => setCreateOpen(true)}
        >
          {t('inst.firstInstance')}
        </Button>
      </div>
    );

  return (
    <>
      {!apiKey && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message={t('inst.noApiKey')}
        />
      )}
      {billing && (
        <div
          className={
            'wx-plan-strip' +
            (billing.subscription_status === 'grace'
              ? ' is-warning'
              : billing.subscription_status === 'active'
                ? ''
                : ' is-error')
          }
        >
          <span className="wx-plan-name">
            {t('common.planSuffix', { plan: planDisplayName(billing.plan, billing.plans) })}
          </span>
          <span className="wx-plan-meta">
            {t('inst.planUsed', {
              used: billing.instances_used,
              limit: billing.instance_limit,
            })}
          </span>
          <span className="wx-plan-meta">
            {t('inst.subscription', {
              status:
                billing.subscription_status === 'active'
                  ? t('inst.sub.active')
                  : billing.subscription_status === 'grace'
                    ? billing.grace_ends_at
                      ? t('inst.sub.graceUntil', { time: formatDateTime(billing.grace_ends_at) })
                      : t('inst.sub.grace')
                    : billing.subscription_status === 'suspended'
                      ? t('inst.sub.suspended')
                      : t('inst.sub.cancelled'),
            })}
            {billing.subscription_status === 'active' && billing.subscription_ends_at
              ? ` · ${t('inst.sub.until', { time: formatDateTime(billing.subscription_ends_at) })}`
              : ''}
          </span>
        </div>
      )}
      {apiKey && instances.length >= 2 && (
        <p style={{ margin: '0 0 14px', fontSize: 13.5, color: '#42565e' }}>
          {t('inst.summary.total')}: <strong>{instances.length}</strong>
          {' · '}
          {t('common.connected')}:{' '}
          <strong style={{ color: '#1c7c4d' }}>{connectedCount}</strong>
          {restrictedCount > 0 && (
            <>
              {' · '}
              {t('common.restricted')}:{' '}
              <strong style={{ color: '#b7791f' }}>{restrictedCount}</strong>
            </>
          )}
          {attentionCount > 0 && (
            <>
              {' · '}
              {t('inst.summary.attention')}:{' '}
              <strong style={{ color: '#b42318' }}>{attentionCount}</strong>
            </>
          )}
        </p>
      )}
      <Card
        title={t('inst.linkedNumbers')}
        extra={
          <Space wrap>
            {instances.length > 2 && (
              <Input
                allowClear
                prefix={<SearchOutlined style={{ color: '#8fa9ae' }} />}
                aria-label={t('inst.searchPlaceholder')}
                placeholder={t('inst.searchPlaceholder')}
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                style={{ width: isPhone ? 170 : 220 }}
              />
            )}
            <Button icon={<ReloadOutlined />} onClick={() => void refresh()} loading={loading}>
              {t('common.refresh')}
            </Button>
            {instances.length > 0 && (
              <Button
                type="primary"
                icon={<PlusOutlined />}
                disabled={!apiKey}
                onClick={() => setCreateOpen(true)}
              >
                {t('inst.addInstance')}
              </Button>
            )}
          </Space>
        }
      >
        {loading && instances.length === 0 ? (
          <Skeleton active paragraph={{ rows: 4 }} />
        ) : isPhone ? (
          // Phone par table ki jagah card — column kat-te nahi,
          // side-scroll nahi lagta.
          visible.length ? (
            visible.map((inst) => (
              <div key={inst.id} style={{ padding: '12px 0', borderTop: '1px solid #e7edef' }}>
                <Space direction="vertical" size={6} style={{ width: '100%' }}>
                  <Space wrap>
                    {avatarNode(inst)}
                    <Typography.Text strong>{inst.name || 'Instance'}</Typography.Text>
                    <StateTag state={inst.state} detail={inst.detail} />
                  </Space>
                  <IdText id={inst.id} maxWidth={280} />
                  <Typography.Text type="secondary">
                    {t('common.number')}: {inst.phone || '—'}
                  </Typography.Text>
                  {inst.detail && <Typography.Text>{inst.detail}</Typography.Text>}
                  {inst.state === 'restricted' && inst.restricted_until && (
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {t('common.restrictedUntil', { time: formatDateTime(inst.restricted_until) })}
                    </Typography.Text>
                  )}
                  {lastDisconnectLine(inst, t, formatDateTime)}
                  {renderActions(inst)}
                </Space>
              </div>
            ))
          ) : (
            emptyNode
          )
        ) : (
          <Table<Instance>
            rowKey="id"
            loading={loading}
            dataSource={visible}
            pagination={TABLE_PAGINATION}
            scroll={{ x: 860 }}
            locale={{ emptyText: emptyNode }}
            columns={[
              {
                title: t('common.instance'),
                width: 280,
                render: (_, inst) => (
                  <Space size={10}>
                    {avatarNode(inst)}
                    <Space direction="vertical" size={0} style={{ minWidth: 0 }}>
                      <Typography.Text strong>{inst.name || 'Instance'}</Typography.Text>
                      <IdText id={inst.id} />
                    </Space>
                  </Space>
                ),
              },
              {
                title: t('common.number'),
                width: 150,
                dataIndex: 'phone',
                render: (phone: string) => phone || <Typography.Text type="secondary">—</Typography.Text>,
              },
              { title: t('common.status'), width: 150, render: (_, inst) => <StateTag state={inst.state} detail={inst.detail} /> },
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
              { title: t('common.action'), width: 210, render: (_, inst) => renderActions(inst, true) },
            ]}
          />
        )}
      </Card>

      <Modal
        width="min(520px, calc(100vw - 32px))"
        title={t('inst.create.title')}
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={() => void createInstance()}
        okText={t('inst.create.ok')}
        cancelText={t('common.cancel')}
        confirmLoading={creating}
      >
        <Field id="inst-create-name" label={t('inst.create.nameLabel')}>
          <Input
            id="inst-create-name"
            placeholder={t('inst.create.namePlaceholder')}
            value={createName}
            onChange={(e) => setCreateName(e.target.value)}
            onPressEnter={() => void createInstance()}
          />
        </Field>
      </Modal>

      <Modal
        width="min(520px, calc(100vw - 32px))"
        title={t('inst.rename.title')}
        open={renameTarget !== null}
        onCancel={() => setRenameTarget(null)}
        onOk={() => void rename()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        confirmLoading={renaming}
        okButtonProps={{ disabled: !renameName.trim() }}
        destroyOnClose
      >
        <Field id="inst-rename-name" label={t('inst.rename.label')}>
          <Input
            id="inst-rename-name"
            placeholder={t('inst.rename.placeholder')}
            value={renameName}
            onChange={(e) => setRenameName(e.target.value)}
            onPressEnter={() => void rename()}
            maxLength={80}
          />
        </Field>
      </Modal>

      <Modal
        title={linkTarget ? t('inst.link.title', { name: linkTarget.name || linkTarget.id }) : t('inst.link.titlePlain')}
        open={linkTarget !== null}
        onCancel={closeLinkModal}
        footer={[
          <Button key="close" onClick={closeLinkModal}>
            {t('common.close')}
          </Button>,
          !linkResult && (
            <Button key="start" type="primary" loading={linking} onClick={() => void startLink()}>
              {t('inst.link.start')}
            </Button>
          ),
        ]}
      >
        {!linkResult ? (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            {connectedCount === 0 && (
              <Alert
                type="warning"
                showIcon
                message={t('inst.link.banWarningTitle')}
                description={t('inst.link.banWarning')}
              />
            )}
            <Typography.Text>{t('inst.link.help')}</Typography.Text>
            <Field id="inst-link-phone" label={t('inst.link.phoneLabel')}>
              <Input
                id="inst-link-phone"
                inputMode="tel"
                placeholder={t('inst.link.phonePlaceholder')}
                value={linkPhone}
                onChange={(e) => setLinkPhone(e.target.value)}
                onPressEnter={() => void startLink()}
              />
            </Field>
          </Space>
        ) : linkState === 'connected' ? (
          <Alert type="success" showIcon message={t('inst.link.done')} />
        ) : (
          <Space direction="vertical" align="center" style={{ width: '100%' }}>
            {linkResult.qr ? (
              <>
                <QRCode value={linkResult.qr} size={256} />
                <Typography.Text>{t('inst.link.qrHelp')}</Typography.Text>
              </>
            ) : (
              <>
                <Typography.Text>{t('inst.link.pairingCode')}</Typography.Text>
                <Typography.Title level={1} style={{ margin: 0, letterSpacing: 4 }}>
                  {linkResult.pairing_code}
                </Typography.Title>
                <Typography.Text>{t('inst.link.pairingHelp')}</Typography.Text>
              </>
            )}
            <Space>
              <Spin size="small" />
              <Typography.Text type="secondary">
                {t('inst.link.waiting', {
                  state: linkState ? t(stateTag[linkState].label) : '—',
                })}
              </Typography.Text>
            </Space>
            {linkMadeAt !== null && (
              <>
                <Typography.Text type="secondary" style={{ textAlign: 'center', fontSize: 12.5 }}>
                  {t('inst.link.qrAge', {
                    seconds: Math.max(0, Math.floor((nowTick - linkMadeAt) / 1000)),
                  })}
                </Typography.Text>
                <Button icon={<ReloadOutlined />} loading={linking} onClick={() => void startLink()}>
                  {t('inst.link.newCode')}
                </Button>
              </>
            )}
          </Space>
        )}
      </Modal>

      <Modal
        title={mediaTarget ? t('inst.media.title', { name: mediaTarget.name || mediaTarget.id }) : t('inst.media.titlePlain')}
        open={mediaTarget !== null}
        onCancel={() => setMediaTarget(null)}
        onOk={() => void sendMedia()}
        okText={t('inst.media.send')}
        cancelText={t('common.cancel')}
        confirmLoading={sendingMedia}
        okButtonProps={{
          disabled:
            !mediaTo.trim() ||
            (mediaSource === 'url' ? !mediaUrl.trim() : mediaFile === null),
        }}
      >
        <Space direction="vertical" size={14} style={{ width: '100%' }}>
          <Field id="inst-media-to" label={t('inst.media.recipient')}>
            <Input
              id="inst-media-to"
              placeholder="91XXXXXXXXXX"
              value={mediaTo}
              onChange={(e) => setMediaTo(e.target.value)}
            />
          </Field>
          <Field id="inst-media-type" label={t('inst.media.type')}>
          <Select<MediaType>
            id="inst-media-type"
            style={{ width: '100%' }}
            value={mediaType}
            onChange={setMediaType}
            options={[
              { value: 'image', label: t('inst.media.photo') },
              { value: 'video', label: t('inst.media.video') },
              { value: 'document', label: t('inst.media.document') },
              { value: 'audio', label: t('inst.media.audio') },
            ]}
          />
          </Field>
          <Radio.Group
            aria-label={t('inst.media.type')}
            value={mediaSource}
            onChange={(e) => setMediaSource(e.target.value as 'url' | 'file')}
          >
            <Radio value="url">{t('inst.media.fromUrl')}</Radio>
            <Radio value="file">{t('inst.media.fileUpload')}</Radio>
          </Radio.Group>
          {mediaSource === 'url' ? (
            <Field id="inst-media-url" label={t('inst.media.urlLabel')}>
              <Input
                id="inst-media-url"
                placeholder="https://example.com/photo.jpg"
                value={mediaUrl}
                onChange={(e) => setMediaUrl(e.target.value)}
              />
            </Field>
          ) : (
            <Field id="inst-media-file" label={t('inst.media.fileLabel')}>
            <Upload
              maxCount={1}
              beforeUpload={(file) => {
                setMediaFile(file);
                return false;
              }}
              onRemove={() => setMediaFile(null)}
            >
              <Button icon={<UploadOutlined />}>{t('inst.media.chooseFile')}</Button>
            </Upload>
            </Field>
          )}
          <Field id="inst-media-caption" label={t('inst.media.caption')}>
          <Input.TextArea
            id="inst-media-caption"
            rows={2}
            placeholder={t('inst.media.captionPlaceholder')}
            value={mediaCaption}
            onChange={(e) => setMediaCaption(e.target.value)}
          />
          </Field>
        </Space>
      </Modal>

      <Drawer
        title={groupTarget ? t('inst.group.title', { name: groupTarget.name || groupTarget.id }) : t('inst.group.titlePlain')}
        open={groupTarget !== null}
        onClose={() => setGroupTarget(null)}
        width="min(520px, 100vw)"
      >
        <Space direction="vertical" style={{ width: '100%' }} size="large">
          <Table<Group>
            rowKey="id"
            size="small"
            scroll={{ x: 480 }}
            loading={groupsLoading}
            dataSource={groups}
            locale={{
              emptyText: (
                <div className="wx-empty">
                  <div className="wx-empty-title">{t('inst.group.emptyTitle')}</div>
                  <p className="wx-empty-text">{t('inst.group.emptyText')}</p>
                </div>
              ),
            }}
            pagination={TABLE_PAGINATION}
            columns={[
              {
                title: t('common.group'),
                render: (_, group) => (
                  <Space direction="vertical" size={0}>
                    <Typography.Text strong>{group.name || '—'}</Typography.Text>
                    <IdText id={group.id} />
                  </Space>
                ),
              },
              { title: t('inst.group.members'), dataIndex: 'participant_count' },
              {
                title: t('common.action'),
                render: (_, group) => (
                  <Button size="small" onClick={() => void copyInviteLink(group)}>
                    {t('inst.group.copyInvite')}
                  </Button>
                ),
              },
            ]}
          />
          <div>
            <Typography.Text strong style={{ display: 'block', marginBottom: 12 }}>
              {t('inst.group.newGroup')}
            </Typography.Text>
            <Space direction="vertical" size={14} style={{ width: '100%' }}>
              <Field id="inst-group-name" label={t('inst.group.nameLabel')}>
              <Input
                id="inst-group-name"
                placeholder={t('inst.group.namePlaceholder')}
                value={newGroupName}
                onChange={(e) => setNewGroupName(e.target.value)}
                maxLength={25}
              />
              </Field>
              <Field id="inst-group-members" label={t('inst.group.membersLabel')}>
              <Input.TextArea
                id="inst-group-members"
                rows={3}
                placeholder={t('inst.group.membersPlaceholder')}
                value={newGroupMembers}
                onChange={(e) => setNewGroupMembers(e.target.value)}
              />
              </Field>
              <Button
                type="primary"
                icon={<PlusOutlined />}
                loading={creatingGroup}
                disabled={!newGroupName.trim()}
                onClick={() => void createGroup()}
              >
                {t('inst.group.create')}
              </Button>
            </Space>
          </div>
        </Space>
      </Drawer>
      <Modal
        width="min(520px, calc(100vw - 32px))"
        title={
          checkpointTarget
            ? t('inst.checkpoint.title', { name: checkpointTarget.name || checkpointTarget.id })
            : t('inst.checkpoint.titlePlain')
        }
        open={checkpointTarget !== null}
        onCancel={() => setCheckpointTarget(null)}
        onOk={() => void runCheckpoint()}
        okText={checkpointMode === 'export' ? t('inst.checkpoint.exportBtn') : t('inst.checkpoint.importBtn')}
        cancelText={t('common.cancel')}
        confirmLoading={checkpointBusy}
      >
        <Space direction="vertical" style={{ width: '100%' }}>
          <Alert
            type="warning"
            showIcon
            message={t('inst.checkpoint.warning')}
          />
          <Field id="inst-checkpoint-mode" label={t('inst.checkpoint.modeLabel')}>
          <Radio.Group
            value={checkpointMode}
            onChange={(e) => setCheckpointMode(e.target.value as 'export' | 'import')}
          >
            <Radio value="export">{t('inst.checkpoint.exportRadio')}</Radio>
            <Radio value="import">{t('inst.checkpoint.importRadio')}</Radio>
          </Radio.Group>
          </Field>
          <Typography.Text>
            {checkpointMode === 'export'
              ? t('inst.checkpoint.exportHelp')
              : t('inst.checkpoint.importHelp')}
          </Typography.Text>
          {checkpointMode === 'import' && (
            <Field id="inst-checkpoint-file" label={t('inst.checkpoint.fileLabel')}>
            <Upload
              maxCount={1}
              beforeUpload={(file) => {
                setCheckpointFile(file);
                return false;
              }}
              onRemove={() => setCheckpointFile(null)}
            >
              <Button icon={<UploadOutlined />}>{t('inst.checkpoint.chooseFile')}</Button>
            </Upload>
            </Field>
          )}
          <Field id="inst-checkpoint-pass" label={t('inst.checkpoint.passLabel')}>
          <Input.Password
            id="inst-checkpoint-pass"
            placeholder={t('inst.checkpoint.passPlaceholder')}
            value={checkpointPass}
            onChange={(e) => setCheckpointPass(e.target.value)}
          />
          </Field>
        </Space>
      </Modal>
    </>
  );
}
