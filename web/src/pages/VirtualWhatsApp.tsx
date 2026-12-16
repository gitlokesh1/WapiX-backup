import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  App,
  Avatar,
  Button,
  Dropdown,
  Image,
  Input,
  Modal,
  Skeleton,
  Spin,
  Tooltip,
} from 'antd';
import {
  ArrowLeftOutlined,
  AudioOutlined,
  CheckOutlined,
  ClockCircleOutlined,
  ContactsOutlined,
  DeleteOutlined,
  DownloadOutlined,
  EnvironmentOutlined,
  ExclamationCircleOutlined,
  FileTextOutlined,
  LoadingOutlined,
  MessageOutlined,
  PaperClipOutlined,
  PictureOutlined,
  PlusOutlined,
  ReloadOutlined,
  SearchOutlined,
  SendOutlined,
  SmileOutlined,
  TeamOutlined,
  VideoCameraOutlined,
} from '@ant-design/icons';
import {
  api,
  chatApi,
  type ChatMessage,
  type ChatMessageType,
  type ChatSummary,
  type Instance,
  type InstanceState,
  type MediaType,
} from '../api';
import { serverErrorKey, useI18n, type MessageKey, type Translate } from '../i18n';
import { Field, InstanceBar } from '../ui';

// Virtual WhatsApp — instance ki chat screen.
// Baayein chat suchi, daayein baatcheet; phone par ek samay ek
// hissa. Naye sandesh polling se aate hain (khuli chat ~3 second,
// suchi ~5 second), bheja sandesh pehle turant dikhta hai aur
// server ki asal pankti aate hi usse badal jata hai. Media auth
// header ke saath blob bankar aata hai, object URL se dikhta hai.

type LocalMessage = ChatMessage & { local?: boolean; local_url?: string };

interface ActiveChat {
  chat_jid: string;
  phone: string;
  name: string;
  is_group: boolean;
}

type MediaCache = Map<string, Promise<string>>;

const LOCALE_TAG = { en: 'en-IN', hi: 'hi-IN', zh: 'zh-CN' } as const;
const AVATAR_COLORS = ['#0e7c86', '#0b5563', '#12707c', '#0a5a62', '#476068', '#8a5a12'];
const PAGE_SIZE = 50;

function jidUser(jid: string): string {
  return (jid || '').split('@')[0].split(':')[0];
}

function chatDisplayName(chat: { name: string; phone: string; chat_jid: string }): string {
  return chat.name?.trim() || chat.phone || jidUser(chat.chat_jid) || '—';
}

function avatarColor(seed: string): string {
  let hash = 0;
  for (let i = 0; i < seed.length; i += 1) hash = (hash * 31 + seed.charCodeAt(i)) >>> 0;
  return AVATAR_COLORS[hash % AVATAR_COLORS.length];
}

function ChatAvatar({ chat, size = 42 }: { chat: ActiveChat; size?: number }) {
  const name = chatDisplayName(chat);
  return (
    <Avatar
      size={size}
      style={{
        background: avatarColor(chat.chat_jid),
        color: '#fff',
        fontWeight: 700,
        flex: 'none',
      }}
    >
      {chat.is_group && !chat.name ? (
        <TeamOutlined />
      ) : (
        name.trim().charAt(0).toUpperCase() || '?'
      )}
    </Avatar>
  );
}

const TYPE_LABEL: Record<ChatMessageType, MessageKey> = {
  text: 'chat.type.unknown',
  image: 'chat.type.image',
  video: 'chat.type.video',
  document: 'chat.type.document',
  audio: 'chat.type.audio',
  sticker: 'chat.type.sticker',
  location: 'chat.type.location',
  contact: 'chat.type.contact',
  reaction: 'chat.type.reaction',
  unknown: 'chat.type.unknown',
};

function typeIcon(type: ChatMessageType): React.ReactNode {
  switch (type) {
    case 'image':
    case 'sticker':
      return <PictureOutlined />;
    case 'video':
      return <VideoCameraOutlined />;
    case 'audio':
      return <AudioOutlined />;
    case 'document':
      return <FileTextOutlined />;
    case 'location':
      return <EnvironmentOutlined />;
    case 'contact':
      return <ContactsOutlined />;
    case 'reaction':
      return <SmileOutlined />;
    default:
      return <MessageOutlined />;
  }
}

// Suchi me aakhri sandesh ki jhalak — media ho to prakar ka naam
// (caption ho to wo bhi), apna bheja ho to "aap:" aage.
function previewNode(msg: ChatMessage | null, t: Translate): React.ReactNode {
  if (!msg) return null;
  const you = msg.direction === 'out' ? `${t('chat.you')}: ` : '';
  if (msg.type === 'text') return `${you}${msg.text || msg.caption || ''}`;
  const label = t(TYPE_LABEL[msg.type] ?? 'chat.type.unknown');
  const extra = msg.caption || (msg.type === 'document' ? msg.file_name : '');
  return (
    <>
      {typeIcon(msg.type)}
      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
        {you}
        {label}
        {extra ? ` · ${extra}` : ''}
      </span>
    </>
  );
}

function mediaObjectUrl(
  cache: MediaCache,
  apiKey: string,
  instanceId: string,
  messageId: string,
): Promise<string> {
  let pending = cache.get(messageId);
  if (!pending) {
    pending = chatApi
      .fetchMedia(apiKey, instanceId, messageId)
      .then((blob) => URL.createObjectURL(blob));
    // Asafal ho to cache se hatao, taaki "phir koshish" asal me
    // dobara laaye.
    pending.catch(() => cache.delete(messageId));
    cache.set(messageId, pending);
  }
  return pending;
}

// Ek sandesh ka media — photo (dabane par bada), video/audio
// player, document download button. Blob auth ke saath aata hai.
function MessageMedia({
  apiKey,
  instanceId,
  msg,
  cache,
}: {
  apiKey: string;
  instanceId: string;
  msg: LocalMessage;
  cache: MediaCache;
}) {
  const { t } = useI18n();
  const [url, setUrl] = useState<string>(msg.local_url ?? '');
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [downloading, setDownloading] = useState(false);
  const autoLoad =
    msg.type === 'image' || msg.type === 'video' || msg.type === 'audio' || msg.type === 'sticker';

  useEffect(() => {
    if (msg.local_url) {
      setUrl(msg.local_url);
      return;
    }
    if (!autoLoad || !msg.has_media) return;
    let alive = true;
    setFailed(false);
    mediaObjectUrl(cache, apiKey, instanceId, msg.id)
      .then((objectUrl) => alive && setUrl(objectUrl))
      .catch(() => alive && setFailed(true));
    return () => {
      alive = false;
    };
  }, [apiKey, instanceId, msg.id, msg.local_url, msg.has_media, autoLoad, cache, attempt]);

  if (failed) {
    return (
      <div className="wx-media-error">
        <ExclamationCircleOutlined />
        <span>{t('chat.mediaFailed')}</span>
        <Button
          size="small"
          type="text"
          icon={<ReloadOutlined />}
          onClick={() => setAttempt((a) => a + 1)}
        >
          {t('common.retry')}
        </Button>
      </div>
    );
  }

  if (!autoLoad) {
    // Document / anya file — dabane par download.
    const download = async () => {
      setDownloading(true);
      try {
        const objectUrl =
          msg.local_url ?? (await mediaObjectUrl(cache, apiKey, instanceId, msg.id));
        const a = document.createElement('a');
        a.href = objectUrl;
        a.download = msg.file_name || 'file';
        a.click();
      } catch {
        setFailed(true);
      } finally {
        setDownloading(false);
      }
    };
    return (
      <div className="wx-doc-row">
        <span className="wx-doc-icon">{typeIcon(msg.type)}</span>
        <span className="wx-doc-name" title={msg.file_name || t(TYPE_LABEL[msg.type])}>
          {msg.file_name || t(TYPE_LABEL[msg.type])}
        </span>
        <Button
          size="small"
          icon={<DownloadOutlined />}
          loading={downloading}
          onClick={() => void download()}
        >
          {t('chat.download')}
        </Button>
      </div>
    );
  }

  if (!url) {
    return (
      <div className="wx-media-loading">
        <Spin />
      </div>
    );
  }

  if (msg.type === 'video') {
    return (
      <div className="wx-bubble-media">
        <video src={url} controls playsInline preload="metadata" />
      </div>
    );
  }
  if (msg.type === 'audio') {
    return (
      <div className="wx-bubble-media">
        <audio src={url} controls preload="metadata" />
      </div>
    );
  }
  // Photo / sticker — dabane par bada roop (Ant Design preview).
  return (
    <div className="wx-bubble-media">
      <Image
        src={url}
        alt={t(TYPE_LABEL[msg.type])}
        style={msg.type === 'sticker' ? { width: 160 } : undefined}
      />
    </div>
  );
}

export default function VirtualWhatsAppPage({
  apiKey,
  instance,
  readOnly,
  onBack,
}: {
  apiKey: string;
  instance: Instance;
  // Admin ka read-only "customer ki tarah dekho" roop — bhejne
  // wale hisse band rahenge, padha-nishan bhi nahi lagega.
  readOnly: boolean;
  onBack: () => void;
}) {
  const { t, lang, formatDate } = useI18n();
  const { message } = App.useApp();
  const locale = LOCALE_TAG[lang];

  const errText = useCallback(
    (e: unknown, fallback: MessageKey): string => {
      if (e instanceof Error) {
        const k = serverErrorKey(e.message);
        return k ? t(k) : e.message;
      }
      return t(fallback);
    },
    [t],
  );

  const [instanceState, setInstanceState] = useState<InstanceState>(instance.state);
  const [chats, setChats] = useState<ChatSummary[]>([]);
  const [syntheticChats, setSyntheticChats] = useState<ChatSummary[]>([]);
  const [chatsLoading, setChatsLoading] = useState(true);
  const [listError, setListError] = useState('');
  const [search, setSearch] = useState('');

  const [active, setActive] = useState<ActiveChat | null>(null);
  const [messages, setMessages] = useState<LocalMessage[]>([]);
  const [messagesLoading, setMessagesLoading] = useState(false);
  const [messagesError, setMessagesError] = useState('');
  const [hasOlder, setHasOlder] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [draft, setDraft] = useState('');

  const [newChatOpen, setNewChatOpen] = useState(false);
  const [newChatNumber, setNewChatNumber] = useState('');
  const [newChatError, setNewChatError] = useState('');

  const [attach, setAttach] = useState<{
    type: 'image' | 'video' | 'document';
    file: File;
    url: string;
  } | null>(null);
  const [attachCaption, setAttachCaption] = useState('');

  const [recording, setRecording] = useState(false);
  const [recordSeconds, setRecordSeconds] = useState(0);

  const activeRef = useRef<ActiveChat | null>(null);
  const messagesRef = useRef<LocalMessage[]>([]);
  const chatsRef = useRef<ChatSummary[]>([]);
  const searchRef = useRef('');
  const listTokenRef = useRef(0);
  const messagesTokenRef = useRef(0);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const nearBottomRef = useRef(true);
  const pendingScrollRef = useRef<'bottom' | 'preserve' | null>(null);
  const preserveHeightRef = useRef(0);
  const mediaCacheRef = useRef<MediaCache>(new Map());
  const localUrlsRef = useRef<Set<string>>(new Set());
  const retryFilesRef = useRef<
    Map<string, { file: File; type: MediaType; caption?: string }>
  >(new Map());
  const photoInputRef = useRef<HTMLInputElement | null>(null);
  const videoInputRef = useRef<HTMLInputElement | null>(null);
  const documentInputRef = useRef<HTMLInputElement | null>(null);
  const recorderRef = useRef<MediaRecorder | null>(null);
  const recordStreamRef = useRef<MediaStream | null>(null);
  const recordChunksRef = useRef<Blob[]>([]);
  const recordModeRef = useRef<'send' | 'cancel'>('cancel');
  const recordStartedRef = useRef(0);
  const recordChatRef = useRef<ActiveChat | null>(null);

  const updateMessages = useCallback((fn: (prev: LocalMessage[]) => LocalMessage[]) => {
    const next = fn(messagesRef.current);
    messagesRef.current = next;
    setMessages(next);
    return next;
  }, []);

  const zeroUnread = useCallback((chatJid: string) => {
    setChats((prev) =>
      prev.map((c) => (c.chat_jid === chatJid && c.unread ? { ...c, unread: 0 } : c)),
    );
    setSyntheticChats((prev) =>
      prev.map((c) => (c.chat_jid === chatJid && c.unread ? { ...c, unread: 0 } : c)),
    );
  }, []);

  const markRead = useCallback(
    (chatJid: string) => {
      zeroUnread(chatJid);
      if (readOnly) return;
      chatApi.markRead(apiKey, instance.id, chatJid).catch(() => {
        // Nishan na lage to agli baar chat khulne par phir koshish hogi.
      });
    },
    [apiKey, instance.id, readOnly, zeroUnread],
  );

  // --- Chat suchi ---
  const fetchChats = useCallback(
    async (q: string, silent = false) => {
      const token = ++listTokenRef.current;
      if (!silent) setChatsLoading(true);
      try {
        const list = await chatApi.listChats(apiKey, instance.id, {
          q: q.trim() || undefined,
          limit: 100,
          offset: 0,
        });
        if (token !== listTokenRef.current) return;
        const openJid = activeRef.current?.chat_jid;
        const cleaned = list.map((c) =>
          c.chat_jid === openJid && c.unread ? { ...c, unread: 0 } : c,
        );
        chatsRef.current = cleaned;
        setChats(cleaned);
        setListError('');
        // Khuli chat ka naam suchi se taaza rakho (nayi chat me
        // naam baad me aata hai).
        const open = openJid ? cleaned.find((c) => c.chat_jid === openJid) : undefined;
        if (open && activeRef.current) {
          const next: ActiveChat = {
            chat_jid: open.chat_jid,
            phone: open.phone || activeRef.current.phone,
            name: open.name || activeRef.current.name,
            is_group: open.is_group,
          };
          if (
            next.name !== activeRef.current.name ||
            next.phone !== activeRef.current.phone ||
            next.is_group !== activeRef.current.is_group
          ) {
            activeRef.current = next;
            setActive(next);
          }
        }
      } catch (e) {
        if (token !== listTokenRef.current) return;
        // Polling ki galti par purani suchi hi dikhti rahe; khaali
        // ho tabhi galti ka sandesh.
        if (chatsRef.current.length === 0) setListError(errText(e, 'chat.listFailed'));
      } finally {
        if (token === listTokenRef.current) setChatsLoading(false);
      }
    },
    [apiKey, instance.id, errText],
  );

  useEffect(() => {
    void fetchChats('');
  }, [fetchChats]);

  // Khoj — thoda ruk kar, taaki har akshar par request na jaye.
  useEffect(() => {
    searchRef.current = search;
    const id = window.setTimeout(() => void fetchChats(search, true), 350);
    return () => window.clearTimeout(id);
  }, [search, fetchChats]);

  // Suchi har ~5 second taaza.
  useEffect(() => {
    const id = window.setInterval(() => {
      if (!document.hidden) void fetchChats(searchRef.current, true);
    }, 5000);
    return () => window.clearInterval(id);
  }, [fetchChats]);

  // Instance ki sthiti — chetaavni patti ke liye.
  useEffect(() => {
    const id = window.setInterval(() => {
      if (document.hidden) return;
      api
        .getInstance(apiKey, instance.id)
        .then((inst) => setInstanceState(inst.state))
        .catch(() => undefined);
    }, 15000);
    return () => window.clearInterval(id);
  }, [apiKey, instance.id]);

  // --- Baatcheet ---
  // Server ki panktiyaan maujooda me milao: sthiti taaza hoti hai,
  // naye judte hain, aur apna turant-dikhaya (optimistic) sandesh
  // asal pankti aate hi hat jata hai.
  const mergeIncoming = useCallback(
    (incoming: ChatMessage[]): ChatMessage[] => {
      const prev = messagesRef.current;
      const knownIds = new Set(prev.filter((m) => !m.local).map((m) => m.id));
      const newOnes = incoming.filter((m) => !knownIds.has(m.id));
      const byId = new Map<string, LocalMessage>(prev.map((m) => [m.id, m]));
      for (const msg of incoming) byId.set(msg.id, { ...msg });
      let next = [...byId.values()];
      for (const fresh of newOnes) {
        if (fresh.direction !== 'out') continue;
        const idx = next.findIndex(
          (m) =>
            m.local &&
            m.status !== 'failed' &&
            m.type === fresh.type &&
            (fresh.type === 'text'
              ? m.text === fresh.text
              : fresh.type === 'document'
                ? m.file_name === fresh.file_name
                : (m.caption || '') === (fresh.caption || '')),
        );
        if (idx >= 0) {
          const [removed] = next.splice(idx, 1);
          retryFilesRef.current.delete(removed.id);
        }
      }
      next = next.sort(
        (a, b) => new Date(a.created_at).getTime() - new Date(b.created_at).getTime(),
      );
      messagesRef.current = next;
      setMessages(next);
      return newOnes;
    },
    [],
  );

  const loadMessages = useCallback(
    async (chat: ActiveChat) => {
      const token = ++messagesTokenRef.current;
      setMessagesLoading(true);
      setMessagesError('');
      try {
        const list = await chatApi.listMessages(apiKey, instance.id, {
          chatJid: chat.chat_jid,
          limit: PAGE_SIZE,
        });
        if (token !== messagesTokenRef.current) return;
        messagesRef.current = list;
        setMessages(list);
        setHasOlder(list.length >= PAGE_SIZE);
        pendingScrollRef.current = 'bottom';
        nearBottomRef.current = true;
      } catch (e) {
        if (token !== messagesTokenRef.current) return;
        setMessagesError(errText(e, 'chat.messagesFailed'));
      } finally {
        if (token === messagesTokenRef.current) setMessagesLoading(false);
      }
    },
    [apiKey, instance.id, errText],
  );

  const openChat = useCallback(
    (chat: ActiveChat) => {
      activeRef.current = chat;
      setActive(chat);
      messagesRef.current = [];
      setMessages([]);
      setHasOlder(false);
      setDraft('');
      void loadMessages(chat);
      markRead(chat.chat_jid);
    },
    [loadMessages, markRead],
  );

  const closeChat = useCallback(() => {
    messagesTokenRef.current += 1;
    activeRef.current = null;
    setActive(null);
    messagesRef.current = [];
    setMessages([]);
    setMessagesError('');
  }, []);

  // Khuli chat me har ~3 second naye sandesh. after_id pichhle
  // kuch sandeshon se pehle wala rakha hai, taaki katar me pade
  // sandesh ki sthiti (queued → sent) bhi taaza hoti rahe.
  const pollMessages = useCallback(
    async (force = false) => {
      const chat = activeRef.current;
      if (!chat || (document.hidden && !force)) return;
      const real = messagesRef.current.filter((m) => !m.local);
      const anchor =
        real.length > 30 ? real[real.length - 30].id : undefined;
      try {
        const list = await chatApi.listMessages(apiKey, instance.id, {
          chatJid: chat.chat_jid,
          limit: PAGE_SIZE,
          afterId: anchor,
        });
        if (activeRef.current?.chat_jid !== chat.chat_jid) return;
        const wasNearBottom = nearBottomRef.current;
        const newOnes = mergeIncoming(list);
        if (newOnes.length > 0) {
          if (newOnes.some((m) => m.direction === 'in')) markRead(chat.chat_jid);
          if (wasNearBottom || newOnes.some((m) => m.direction === 'out')) {
            pendingScrollRef.current = 'bottom';
          }
          void fetchChats(searchRef.current, true);
        }
      } catch {
        // Ek poll fail ho to chup raho, agla phir koshish karega.
      }
    },
    [apiKey, instance.id, mergeIncoming, markRead, fetchChats],
  );

  useEffect(() => {
    const id = window.setInterval(() => void pollMessages(), 3000);
    return () => window.clearInterval(id);
  }, [pollMessages]);

  const loadOlder = useCallback(async () => {
    const chat = activeRef.current;
    const first = messagesRef.current.find((m) => !m.local);
    if (!chat || !first || loadingOlder) return;
    setLoadingOlder(true);
    preserveHeightRef.current = scrollRef.current?.scrollHeight ?? 0;
    try {
      const list = await chatApi.listMessages(apiKey, instance.id, {
        chatJid: chat.chat_jid,
        limit: PAGE_SIZE,
        beforeId: first.id,
      });
      if (activeRef.current?.chat_jid !== chat.chat_jid) return;
      pendingScrollRef.current = 'preserve';
      mergeIncoming(list);
      setHasOlder(list.length >= PAGE_SIZE);
    } catch (e) {
      message.error(errText(e, 'chat.messagesFailed'));
    } finally {
      setLoadingOlder(false);
    }
  }, [apiKey, instance.id, loadingOlder, mergeIncoming, errText, message]);

  // Naye sandesh aane par neeche chipke raho (agar pehle se neeche
  // the); purane laane par jagah wahi rahe.
  useEffect(() => {
    const el = scrollRef.current;
    if (!el || !pendingScrollRef.current) return;
    if (pendingScrollRef.current === 'bottom') {
      el.scrollTop = el.scrollHeight;
      // Media (photo/video) blob baad me load hokar unchai badha
      // deta hai — neeche chipke hon to kuch pal baad phir neeche
      // le jao, warna aakhri sandesh aadha kata reh jaata hai.
      const stick = () => {
        if (nearBottomRef.current && scrollRef.current) {
          scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
        }
      };
      requestAnimationFrame(stick);
      window.setTimeout(stick, 350);
      window.setTimeout(stick, 900);
    } else {
      el.scrollTop += el.scrollHeight - preserveHeightRef.current;
    }
    pendingScrollRef.current = null;
  }, [messages]);

  const onMessagesScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    nearBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 160;
    if (el.scrollTop < 40 && hasOlder && !loadingOlder && !messagesLoading) {
      void loadOlder();
    }
  };

  // Page band hone par blob URL aur recording saaf karo.
  useEffect(() => {
    const cache = mediaCacheRef.current;
    const localUrls = localUrlsRef.current;
    return () => {
      cache.forEach((pending) => {
        pending.then((url) => URL.revokeObjectURL(url)).catch(() => undefined);
      });
      localUrls.forEach((url) => URL.revokeObjectURL(url));
      recordModeRef.current = 'cancel';
      try {
        recorderRef.current?.stop();
      } catch {
        // Pehle se band ho to kuch nahi karna.
      }
      recordStreamRef.current?.getTracks().forEach((track) => track.stop());
    };
  }, []);

  // --- Bhejna ---
  const recipientOf = (chat: ActiveChat): string =>
    chat.is_group ? chat.chat_jid : chat.phone || jidUser(chat.chat_jid);

  const touchSynthetic = useCallback((chatJid: string, msg: LocalMessage) => {
    setSyntheticChats((prev) =>
      prev.map((c) =>
        c.chat_jid === chatJid
          ? { ...c, last_at: msg.created_at, last_message: msg }
          : c,
      ),
    );
  }, []);

  const patchLocal = useCallback(
    (localId: string, patch: Partial<LocalMessage>) => {
      updateMessages((prev) =>
        prev.map((m) => (m.id === localId ? { ...m, ...patch } : m)),
      );
    },
    [updateMessages],
  );

  const deliverText = useCallback(
    async (chat: ActiveChat, localId: string, text: string) => {
      try {
        await chatApi.sendText(apiKey, instance.id, recipientOf(chat), text);
        patchLocal(localId, { status: 'queued', error: null });
        if (activeRef.current?.chat_jid === chat.chat_jid) void pollMessages(true);
        void fetchChats(searchRef.current, true);
      } catch (e) {
        const reason = errText(e, 'chat.sendFailed');
        patchLocal(localId, { status: 'failed', error: reason });
        if (activeRef.current?.chat_jid !== chat.chat_jid) message.error(reason);
      }
    },
    [apiKey, instance.id, patchLocal, pollMessages, fetchChats, errText, message],
  );

  const deliverMedia = useCallback(
    async (
      chat: ActiveChat,
      localId: string,
      type: MediaType,
      file: File,
      caption?: string,
    ) => {
      try {
        await api.sendMediaFile(apiKey, instance.id, {
          to: recipientOf(chat),
          type,
          caption: caption || undefined,
          file,
        });
        patchLocal(localId, { status: 'queued', error: null });
        if (activeRef.current?.chat_jid === chat.chat_jid) void pollMessages(true);
        void fetchChats(searchRef.current, true);
      } catch (e) {
        const reason = errText(e, type === 'audio' ? 'chat.voiceFailed' : 'chat.sendFailed');
        patchLocal(localId, { status: 'failed', error: reason });
        if (activeRef.current?.chat_jid !== chat.chat_jid) message.error(reason);
      }
    },
    [apiKey, instance.id, patchLocal, pollMessages, fetchChats, errText, message],
  );

  const makeLocal = (chat: ActiveChat, partial: Partial<LocalMessage>): LocalMessage => ({
    id: `local-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    direction: 'out',
    chat_jid: chat.chat_jid,
    from: '',
    to: recipientOf(chat),
    type: 'text',
    text: '',
    caption: '',
    file_name: '',
    mime_type: '',
    has_media: false,
    status: 'sending',
    wa_message_id: '',
    created_at: new Date().toISOString(),
    error: null,
    local: true,
    ...partial,
  });

  const appendLocal = (chat: ActiveChat, msg: LocalMessage) => {
    if (activeRef.current?.chat_jid === chat.chat_jid) {
      pendingScrollRef.current = 'bottom';
      nearBottomRef.current = true;
      updateMessages((prev) => [...prev, msg]);
    }
    touchSynthetic(chat.chat_jid, msg);
  };

  const sendDraft = () => {
    const chat = activeRef.current;
    const text = draft.trim();
    if (!chat || !text || readOnly) return;
    const msg = makeLocal(chat, { type: 'text', text });
    appendLocal(chat, msg);
    setDraft('');
    void deliverText(chat, msg.id, text);
  };

  const retrySend = (msg: LocalMessage) => {
    const chat = activeRef.current;
    if (!chat || readOnly) return;
    if (msg.local) {
      patchLocal(msg.id, { status: 'sending', error: null });
      if (msg.type === 'text') {
        void deliverText(chat, msg.id, msg.text);
      } else {
        const kept = retryFilesRef.current.get(msg.id);
        if (kept) void deliverMedia(chat, msg.id, kept.type, kept.file, kept.caption);
        else patchLocal(msg.id, { status: 'failed', error: t('chat.sendFailed') });
      }
      return;
    }
    // Server par asafal pada text — nayi pankti bankar phir jayega.
    if (msg.type === 'text' && msg.text) {
      const fresh = makeLocal(chat, { type: 'text', text: msg.text });
      appendLocal(chat, fresh);
      void deliverText(chat, fresh.id, msg.text);
    }
  };

  // --- Attach (photo / video / document, caption ke saath) ---
  const onFileChosen = (type: 'image' | 'video' | 'document', file: File | undefined) => {
    if (!file) return;
    setAttachCaption('');
    setAttach({ type, file, url: URL.createObjectURL(file) });
  };

  const closeAttach = () => {
    if (attach) URL.revokeObjectURL(attach.url);
    setAttach(null);
    setAttachCaption('');
  };

  const sendAttach = () => {
    const chat = activeRef.current;
    if (!chat || !attach || readOnly) return;
    const caption = attachCaption.trim();
    const msg = makeLocal(chat, {
      type: attach.type,
      caption,
      file_name: attach.file.name,
      mime_type: attach.file.type,
      has_media: true,
      local_url: attach.url,
    });
    localUrlsRef.current.add(attach.url);
    retryFilesRef.current.set(msg.id, {
      file: attach.file,
      type: attach.type,
      caption: caption || undefined,
    });
    appendLocal(chat, msg);
    setAttach(null);
    setAttachCaption('');
    void deliverMedia(chat, msg.id, attach.type, attach.file, caption || undefined);
  };

  // --- Voice note (MediaRecorder) ---
  useEffect(() => {
    if (!recording) return;
    const id = window.setInterval(() => {
      setRecordSeconds(Math.floor((Date.now() - recordStartedRef.current) / 1000));
    }, 500);
    return () => window.clearInterval(id);
  }, [recording]);

  const startRecording = async () => {
    const chat = activeRef.current;
    if (!chat || readOnly || recording) return;
    if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === 'undefined') {
      message.error(t('chat.micUnsupported'));
      return;
    }
    let stream: MediaStream;
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    } catch (e) {
      const name = e instanceof DOMException ? e.name : '';
      message.error(
        name === 'NotAllowedError' || name === 'SecurityError'
          ? t('chat.micDenied')
          : t('chat.micUnsupported'),
      );
      return;
    }
    const mimeType = [
      'audio/ogg;codecs=opus',
      'audio/webm;codecs=opus',
      'audio/mp4',
      'audio/webm',
    ].find((candidate) => MediaRecorder.isTypeSupported(candidate));
    const recorder = new MediaRecorder(stream, mimeType ? { mimeType } : undefined);
    recordStreamRef.current = stream;
    recorderRef.current = recorder;
    recordChunksRef.current = [];
    recordChatRef.current = chat;
    recordModeRef.current = 'cancel';
    recorder.ondataavailable = (event) => {
      if (event.data.size > 0) recordChunksRef.current.push(event.data);
    };
    recorder.onstop = () => {
      stream.getTracks().forEach((track) => track.stop());
      setRecording(false);
      setRecordSeconds(0);
      const targetChat = recordChatRef.current;
      if (recordModeRef.current !== 'send' || !targetChat) return;
      const blobType = recorder.mimeType || mimeType || 'audio/webm';
      const ext = blobType.includes('ogg')
        ? 'ogg'
        : blobType.includes('mp4')
          ? 'm4a'
          : 'webm';
      const file = new File(
        [new Blob(recordChunksRef.current, { type: blobType })],
        `voice-note.${ext}`,
        { type: blobType },
      );
      if (file.size === 0) {
        message.error(t('chat.voiceFailed'));
        return;
      }
      const url = URL.createObjectURL(file);
      localUrlsRef.current.add(url);
      const msg = makeLocal(targetChat, {
        type: 'audio',
        file_name: file.name,
        mime_type: blobType,
        has_media: true,
        local_url: url,
      });
      retryFilesRef.current.set(msg.id, { file, type: 'audio' });
      appendLocal(targetChat, msg);
      void deliverMedia(targetChat, msg.id, 'audio', file);
    };
    recordStartedRef.current = Date.now();
    setRecordSeconds(0);
    recorder.start();
    setRecording(true);
  };

  const stopRecording = (send: boolean) => {
    recordModeRef.current = send ? 'send' : 'cancel';
    try {
      recorderRef.current?.stop();
    } catch {
      setRecording(false);
      recordStreamRef.current?.getTracks().forEach((track) => track.stop());
    }
  };

  // --- Nayi chat ---
  const startNewChat = () => {
    const digits = newChatNumber.replace(/[\s()-]/g, '').replace(/^\+/, '');
    if (!/^\d{7,15}$/.test(digits)) {
      setNewChatError(t('chat.newChatInvalid'));
      return;
    }
    if (recording) stopRecording(false);
    const jid = `${digits}@s.whatsapp.net`;
    setNewChatOpen(false);
    setNewChatNumber('');
    setNewChatError('');
    const existing = chatsRef.current.find((c) => c.chat_jid === jid);
    if (existing) {
      openChat({
        chat_jid: existing.chat_jid,
        phone: existing.phone || digits,
        name: existing.name,
        is_group: existing.is_group,
      });
      return;
    }
    // Suchi me abhi nahi hai — pehla sandesh jaane tak apni
    // asthayi pankti dikhao, taaki chat gum na lage.
    setSyntheticChats((prev) =>
      prev.some((c) => c.chat_jid === jid)
        ? prev
        : [
            {
              chat_jid: jid,
              phone: digits,
              name: '',
              is_group: false,
              unread: 0,
              last_at: new Date().toISOString(),
              last_message: null,
            },
            ...prev,
          ],
    );
    openChat({ chat_jid: jid, phone: digits, name: '', is_group: false });
  };

  // --- Samay ka roop ---
  const timeText = (iso: string): string => {
    const d = new Date(iso);
    return Number.isNaN(d.getTime())
      ? ''
      : d.toLocaleTimeString(locale, { hour: 'numeric', minute: '2-digit' });
  };
  const dayLabel = (iso: string): string => {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '';
    const today = new Date();
    const yesterday = new Date(today);
    yesterday.setDate(today.getDate() - 1);
    if (d.toDateString() === today.toDateString()) return t('chat.today');
    if (d.toDateString() === yesterday.toDateString()) return t('chat.yesterday');
    return formatDate(iso);
  };
  const listTimeText = (iso: string): string => {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '';
    const today = new Date();
    if (d.toDateString() === today.toDateString()) return timeText(iso);
    const yesterday = new Date(today);
    yesterday.setDate(today.getDate() - 1);
    if (d.toDateString() === yesterday.toDateString()) return t('chat.yesterday');
    if (today.getTime() - d.getTime() < 7 * 24 * 60 * 60 * 1000) {
      return d.toLocaleDateString(locale, { weekday: 'short' });
    }
    return formatDate(iso);
  };

  const statusNode = (msg: LocalMessage) => {
    if (msg.direction !== 'out') return null;
    const label =
      msg.status === 'queued'
        ? t('chat.status.queued')
        : msg.status === 'sending'
          ? t('chat.status.sending')
          : msg.status === 'failed'
            ? t('chat.status.failed')
            : t('chat.status.sent');
    const icon =
      msg.status === 'queued' ? (
        <ClockCircleOutlined />
      ) : msg.status === 'sending' ? (
        <LoadingOutlined spin />
      ) : msg.status === 'failed' ? (
        <ExclamationCircleOutlined />
      ) : (
        <CheckOutlined />
      );
    return (
      <Tooltip title={label}>
        <span
          className={`wx-bubble-status${msg.status === 'failed' ? ' is-failed' : ''}`}
          aria-label={label}
          role="img"
        >
          {icon}
        </span>
      </Tooltip>
    );
  };

  const renderMessage = (msg: LocalMessage) => {
    const isOut = msg.direction === 'out';
    const showMedia =
      msg.has_media ||
      Boolean(msg.local_url) ||
      msg.type === 'image' ||
      msg.type === 'video' ||
      msg.type === 'audio' ||
      msg.type === 'document' ||
      msg.type === 'sticker';
    const sender =
      active?.is_group && !isOut && msg.from ? jidUser(msg.from) : '';
    return (
      <div key={msg.id} className={`wx-bubble-row${isOut ? ' is-out' : ''}`}>
        <div className="wx-bubble">
          {sender && <div className="wx-bubble-sender">{sender}</div>}
          {showMedia && (msg.has_media || msg.local_url) ? (
            <MessageMedia
              apiKey={apiKey}
              instanceId={instance.id}
              msg={msg}
              cache={mediaCacheRef.current}
            />
          ) : showMedia ? (
            <div className="wx-bubble-text">
              {typeIcon(msg.type)} {t(TYPE_LABEL[msg.type])}
            </div>
          ) : null}
          {msg.text && msg.text !== msg.caption && (
            <div className="wx-bubble-text">{msg.text}</div>
          )}
          {msg.caption && <div className="wx-bubble-caption">{msg.caption}</div>}
          {!showMedia && !msg.text && !msg.caption && (
            <div className="wx-bubble-text">
              {typeIcon(msg.type)} {t(TYPE_LABEL[msg.type])}
            </div>
          )}
          <div className="wx-bubble-meta">
            <span>{timeText(msg.created_at)}</span>
            {statusNode(msg)}
          </div>
          {isOut && msg.status === 'failed' && (
            <div className="wx-bubble-failed">
              <span>{msg.error || t('chat.failedGeneric')}</span>
              {!readOnly && (msg.local || msg.type === 'text') && (
                <Button
                  size="small"
                  type="text"
                  danger
                  icon={<ReloadOutlined />}
                  onClick={() => retrySend(msg)}
                >
                  {t('chat.retrySend')}
                </Button>
              )}
            </div>
          )}
        </div>
      </div>
    );
  };

  const displayChats = [
    ...syntheticChats.filter(
      (s) =>
        !chats.some((c) => c.chat_jid === s.chat_jid) &&
        (!search.trim() ||
          s.phone.includes(search.trim()) ||
          s.name.toLowerCase().includes(search.trim().toLowerCase())),
    ),
    ...chats,
  ];

  const recordTime = `${Math.floor(recordSeconds / 60)}:${String(recordSeconds % 60).padStart(2, '0')}`;

  return (
    <>
      <div style={{ marginBottom: 12 }}>
        <InstanceBar
          backLabel={t('chat.backToInstances')}
          onBack={onBack}
          name={instance.name || 'Instance'}
          phone={instance.phone}
          state={instanceState}
          detail={instance.detail}
          apiKey={apiKey}
          instanceId={instance.id}
          hasProfilePhoto={instance.has_profile_photo}
          profilePhotoUpdatedAt={instance.profile_photo_updated_at}
          readOnly={readOnly}
        />
      </div>

      {instanceState !== 'connected' && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message={t('chat.notConnectedTitle')}
          description={t('chat.notConnectedText')}
        />
      )}
      {readOnly && (
        <Alert type="info" showIcon style={{ marginBottom: 12 }} message={t('chat.readOnly')} />
      )}

      <div className={`wx-chat-shell${active ? ' has-selection' : ''}`}>
        {/* Chat suchi */}
        <div className="wx-chat-list-pane">
          <div className="wx-chat-list-tools">
            <Input
              allowClear
              prefix={<SearchOutlined style={{ color: '#8fa9ae' }} />}
              aria-label={t('chat.searchPlaceholder')}
              placeholder={t('chat.searchPlaceholder')}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
            <Button
              type="primary"
              icon={<PlusOutlined />}
              onClick={() => {
                setNewChatError('');
                setNewChatOpen(true);
              }}
            >
              {t('chat.newChat')}
            </Button>
          </div>
          <div className="wx-chat-list">
            {chatsLoading && displayChats.length === 0 ? (
              <div style={{ padding: 16 }}>
                <Skeleton active paragraph={{ rows: 5 }} />
              </div>
            ) : listError && displayChats.length === 0 ? (
              <div className="wx-empty">
                <div className="wx-empty-title">{t('chat.listFailed')}</div>
                <p className="wx-empty-text">{listError}</p>
                <Button
                  icon={<ReloadOutlined />}
                  onClick={() => void fetchChats(searchRef.current)}
                >
                  {t('common.retry')}
                </Button>
              </div>
            ) : displayChats.length === 0 ? (
              <div className="wx-empty">
                <div className="wx-empty-title">
                  {search.trim() ? t('chat.searchEmptyTitle') : t('chat.emptyTitle')}
                </div>
                <p className="wx-empty-text">
                  {search.trim()
                    ? t('chat.searchEmptyText', { query: search.trim() })
                    : t('chat.emptyText')}
                </p>
              </div>
            ) : (
              displayChats.map((chat) => {
                const summary: ActiveChat = {
                  chat_jid: chat.chat_jid,
                  phone: chat.phone,
                  name: chat.name,
                  is_group: chat.is_group,
                };
                const unread = active?.chat_jid === chat.chat_jid ? 0 : chat.unread;
                return (
                  <button
                    key={chat.chat_jid}
                    type="button"
                    className={`wx-chat-item${
                      active?.chat_jid === chat.chat_jid ? ' is-selected' : ''
                    }`}
                    onClick={() => {
                      if (recording) stopRecording(false);
                      openChat(summary);
                    }}
                  >
                    <ChatAvatar chat={summary} />
                    <span className="wx-chat-item-main">
                      <span className="wx-chat-item-row">
                        <span className="wx-chat-item-name">
                          {chatDisplayName(summary)}
                          {chat.is_group && (
                            <span style={{ marginLeft: 8, fontSize: 12, color: '#5c6f76', fontWeight: 400 }}>
                              {t('common.group')}
                            </span>
                          )}
                        </span>
                        <span className={`wx-chat-item-time${unread ? ' is-unread' : ''}`}>
                          {chat.last_at ? listTimeText(chat.last_at) : ''}
                        </span>
                      </span>
                      <span className="wx-chat-item-row">
                        <span
                          className={`wx-chat-item-preview${unread ? ' is-unread' : ''}`}
                        >
                          {previewNode(chat.last_message, t)}
                        </span>
                        {unread > 0 && (
                          <span
                            className="wx-chat-unread"
                            aria-label={t('chat.unreadCount', { count: unread })}
                          >
                            {unread > 99 ? '99+' : unread}
                          </span>
                        )}
                      </span>
                    </span>
                  </button>
                );
              })
            )}
          </div>
        </div>

        {/* Baatcheet */}
        <div className="wx-chat-pane">
          {!active ? (
            <div className="wx-chat-select-empty">
              <div className="wx-empty-title">{t('chat.selectTitle')}</div>
              <p className="wx-empty-text">{t('chat.selectText')}</p>
            </div>
          ) : (
            <>
              <div className="wx-chat-head">
                <Button
                  type="text"
                  className="wx-chat-back-phone"
                  icon={<ArrowLeftOutlined />}
                  aria-label={t('chat.backToChats')}
                  onClick={() => {
                    if (recording) stopRecording(false);
                    closeChat();
                  }}
                />
                <ChatAvatar chat={active} size={38} />
                <div style={{ minWidth: 0 }}>
                  <div className="wx-chat-head-name">{chatDisplayName(active)}</div>
                  <div className="wx-chat-head-sub">
                    {active.is_group
                      ? t('common.group')
                      : active.name
                        ? active.phone || jidUser(active.chat_jid)
                        : ''}
                  </div>
                </div>
              </div>

              <div
                className="wx-chat-messages"
                ref={scrollRef}
                onScroll={onMessagesScroll}
              >
                {hasOlder && !messagesLoading && (
                  <Button
                    className="wx-chat-older"
                    size="small"
                    icon={<ReloadOutlined />}
                    loading={loadingOlder}
                    onClick={() => void loadOlder()}
                  >
                    {t('chat.loadOlder')}
                  </Button>
                )}
                {messagesLoading ? (
                  <div style={{ textAlign: 'center', padding: 36 }}>
                    <Spin size="large" />
                  </div>
                ) : messagesError && messages.length === 0 ? (
                  <div className="wx-empty">
                    <div className="wx-empty-title">{t('chat.messagesFailed')}</div>
                    <p className="wx-empty-text">{messagesError}</p>
                    <Button
                      icon={<ReloadOutlined />}
                      onClick={() => active && void loadMessages(active)}
                    >
                      {t('common.retry')}
                    </Button>
                  </div>
                ) : messages.length === 0 ? (
                  <div className="wx-chat-select-empty">
                    <div className="wx-empty-title">{t('chat.noMessagesTitle')}</div>
                    <p className="wx-empty-text">{t('chat.noMessagesText')}</p>
                  </div>
                ) : (
                  messages.map((msg, index) => {
                    const day = dayLabel(msg.created_at);
                    const prevDay =
                      index > 0 ? dayLabel(messages[index - 1].created_at) : '';
                    return (
                      <div key={msg.id} style={{ display: 'contents' }}>
                        {day && day !== prevDay && (
                          <div className="wx-chat-date">{day}</div>
                        )}
                        {renderMessage(msg)}
                      </div>
                    );
                  })
                )}
              </div>

              <div className="wx-chat-composer">
                {recording ? (
                  <div className="wx-recording-bar">
                    <span className="wx-recording-dot" />
                    <span>
                      {t('chat.recording')}{' '}
                      <span className="wx-recording-time">{recordTime}</span>
                    </span>
                    <span style={{ flex: 1 }} />
                    <Button
                      danger
                      icon={<DeleteOutlined />}
                      aria-label={t('chat.cancelRecording')}
                      onClick={() => stopRecording(false)}
                    />
                    <Button
                      type="primary"
                      icon={<SendOutlined />}
                      onClick={() => stopRecording(true)}
                    >
                      {t('chat.stopAndSend')}
                    </Button>
                  </div>
                ) : (
                  <>
                    <Dropdown
                      trigger={['click']}
                      disabled={readOnly}
                      placement="topLeft"
                      menu={{
                        items: [
                          {
                            key: 'photo',
                            icon: <PictureOutlined />,
                            label: t('chat.attachPhoto'),
                            onClick: () => photoInputRef.current?.click(),
                          },
                          {
                            key: 'video',
                            icon: <VideoCameraOutlined />,
                            label: t('chat.attachVideo'),
                            onClick: () => videoInputRef.current?.click(),
                          },
                          {
                            key: 'document',
                            icon: <FileTextOutlined />,
                            label: t('chat.attachDocument'),
                            onClick: () => documentInputRef.current?.click(),
                          },
                        ],
                      }}
                    >
                      <Button
                        className="wx-chat-icon-btn"
                        icon={<PaperClipOutlined />}
                        aria-label={t('chat.attach')}
                        disabled={readOnly}
                      />
                    </Dropdown>
                    <Input.TextArea
                      autoSize={{ minRows: 1, maxRows: 4 }}
                      aria-label={t('chat.messagePlaceholder')}
                      placeholder={t('chat.messagePlaceholder')}
                      value={draft}
                      disabled={readOnly}
                      onChange={(e) => setDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && !e.shiftKey) {
                          e.preventDefault();
                          sendDraft();
                        }
                      }}
                    />
                    <Button
                      className="wx-chat-icon-btn"
                      icon={<AudioOutlined />}
                      aria-label={t('chat.voiceNote')}
                      title={t('chat.voiceNote')}
                      disabled={readOnly}
                      onClick={() => void startRecording()}
                    />
                    <Button
                      type="primary"
                      className="wx-chat-send-btn"
                      icon={<SendOutlined />}
                      aria-label={t('chat.send')}
                      title={t('chat.send')}
                      disabled={readOnly || !draft.trim()}
                      onClick={sendDraft}
                    />
                  </>
                )}
              </div>
            </>
          )}
        </div>
      </div>

      {/* File chunne wale chhupe dabbe */}
      <input
        ref={photoInputRef}
        type="file"
        accept="image/*"
        style={{ display: 'none' }}
        aria-hidden="true"
        tabIndex={-1}
        onChange={(e) => {
          onFileChosen('image', e.target.files?.[0]);
          e.target.value = '';
        }}
      />
      <input
        ref={videoInputRef}
        type="file"
        accept="video/*"
        style={{ display: 'none' }}
        aria-hidden="true"
        tabIndex={-1}
        onChange={(e) => {
          onFileChosen('video', e.target.files?.[0]);
          e.target.value = '';
        }}
      />
      <input
        ref={documentInputRef}
        type="file"
        style={{ display: 'none' }}
        aria-hidden="true"
        tabIndex={-1}
        onChange={(e) => {
          onFileChosen('document', e.target.files?.[0]);
          e.target.value = '';
        }}
      />

      <Modal
        title={t('chat.newChatTitle')}
        open={newChatOpen}
        onCancel={() => setNewChatOpen(false)}
        onOk={startNewChat}
        okText={t('chat.openChat')}
        cancelText={t('common.cancel')}
        width="min(440px, calc(100vw - 32px))"
      >
        <Field id="chat-new-number" label={t('chat.newChatNumberLabel')}>
          <Input
            id="chat-new-number"
            inputMode="tel"
            placeholder={t('chat.newChatPlaceholder')}
            value={newChatNumber}
            status={newChatError ? 'error' : undefined}
            onChange={(e) => {
              setNewChatNumber(e.target.value);
              setNewChatError('');
            }}
            onPressEnter={startNewChat}
          />
        </Field>
        <p className="wx-help" style={{ marginTop: 8 }}>
          {newChatError || t('chat.newChatHelp')}
        </p>
      </Modal>

      <Modal
        title={t('chat.sendAttachment')}
        open={attach !== null}
        onCancel={closeAttach}
        onOk={sendAttach}
        okText={t('chat.send')}
        okButtonProps={{ icon: <SendOutlined /> }}
        cancelText={t('common.cancel')}
        width="min(480px, calc(100vw - 32px))"
      >
        {attach && (
          <>
            <div className="wx-attach-preview" style={{ marginBottom: 14 }}>
              {attach.type === 'image' ? (
                <img src={attach.url} alt={attach.file.name} />
              ) : attach.type === 'video' ? (
                <video src={attach.url} controls playsInline preload="metadata" />
              ) : (
                <div className="wx-doc-row">
                  <span className="wx-doc-icon">
                    <FileTextOutlined />
                  </span>
                  <span className="wx-doc-name" title={attach.file.name}>
                    {attach.file.name}
                  </span>
                </div>
              )}
            </div>
            <Field id="chat-attach-caption" label={t('chat.captionLabel')}>
              <Input.TextArea
                id="chat-attach-caption"
                rows={2}
                placeholder={t('chat.captionPlaceholder')}
                value={attachCaption}
                onChange={(e) => setAttachCaption(e.target.value)}
              />
            </Field>
          </>
        )}
      </Modal>
    </>
  );
}
