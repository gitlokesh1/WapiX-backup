import { Suspense, lazy, useEffect, useState } from 'react';
import { Alert, App as AntdApp, Button, Checkbox, Dropdown, Input, Layout, Menu, Modal, Space, Spin, Tag } from 'antd';
import {
  ApiOutlined,
  DashboardOutlined,
  EllipsisOutlined,
  KeyOutlined,
  LockOutlined,
  LogoutOutlined,
  MessageOutlined,
  MobileOutlined,
  OrderedListOutlined,
  ReadOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  TeamOutlined,
  ToolOutlined,
  UserOutlined,
} from '@ant-design/icons';
// Har page alag chunk me hai — pehla load sirf shell (nav,
// bhasha, session jaanch) ka hai; jo page khulta hai wahi
// chunk aata hai. Admin hisse to aam customer ke page ke saath
// load hi nahi hote.
const InstancesPage = lazy(() => import('./pages/Instances'));
const MessagesPage = lazy(() => import('./pages/Messages'));
const VirtualWhatsAppPage = lazy(() => import('./pages/VirtualWhatsApp'));
const SpecialFeaturesPage = lazy(() => import('./pages/SpecialFeatures'));
const AdminPage = lazy(() => import('./pages/Admin'));
const AdminLoginPage = lazy(() => import('./pages/AdminLogin'));
const ApiKeysPage = lazy(() => import('./pages/ApiKeys'));
const WebhooksPage = lazy(() => import('./pages/Webhooks'));
const ApiDocsPage = lazy(() => import('./pages/ApiDocs'));
const LoginPage = lazy(() => import('./pages/Login'));
const OnboardingChecklist = lazy(() => import('./pages/OnboardingChecklist'));
import {
  MAINTENANCE_EVENT,
  announcementApi,
  authApi,
  billingApi,
  isAdminPortal,
  isMaintenanceError,
  publicStatusApi,
  loadApiKey,
  loadSession,
  saveApiKey,
  saveSession,
  type Announcement,
  type ApiError,
  type BillingMe,
  type Instance,
  type Session,
  type ViewAsResult,
} from './api';
import { BrandLockup } from './brand';
import { LanguageSelector, serverCodeKey, useI18n, type MessageKey } from './i18n';
import { MenuLabel, ProfilePhotoAvatar, useIsPhone } from './ui';

const { Header, Sider, Content } = Layout;

// WapiX dashboard — Ant Design par.
// Proper login hai: customer email+password ya apni API key se;
// bina login dashboard nahi khulta. Admin login aam page par hai
// hi nahi — wo sirf gupt URL par khulta hai (server wahi par
// nishan bhejta hai), isliye yahan uska koi link/menu nahi hai.
// Phone par sidebar band ho jata hai aur header do line me aa jata
// hai, taaki kuch kate nahi.
const PAGES: Record<string, { title: MessageKey; sub: MessageKey }> = {
  instances: { title: 'app.page.instances.title', sub: 'app.page.instances.sub' },
  messages: { title: 'app.page.messages.title', sub: 'app.page.messages.sub' },
  'api-keys': { title: 'app.page.apiKeys.title', sub: 'app.page.apiKeys.sub' },
  webhooks: { title: 'app.page.webhooks.title', sub: 'app.page.webhooks.sub' },
  'api-docs': { title: 'app.page.apiDocs.title', sub: 'app.page.apiDocs.sub' },
  admin: { title: 'app.page.admin.title', sub: 'app.page.admin.sub' },
  'virtual-whatsapp': {
    title: 'app.page.virtualWhatsApp.title',
    sub: 'app.page.virtualWhatsApp.sub',
  },
  'special-features': {
    title: 'app.page.specialFeatures.title',
    sub: 'app.page.specialFeatures.sub',
  },
};

// Admin ke 6 hisse — phone par upar nav ke maujooda ⋮ dropdown
// me aate hain (alag kataar nahi), desktop par sidebar me Admin
// ke neeche. Ye suchi sirf gupt raaste wale admin ko dikhti hai.
const ADMIN_SECTIONS: { key: string; label: MessageKey; icon: React.ReactNode }[] = [
  { key: 'overview', label: 'admin.tab.overview', icon: <DashboardOutlined /> },
  { key: 'customers', label: 'admin.tab.customers', icon: <TeamOutlined /> },
  { key: 'instances', label: 'admin.tab.instances', icon: <MobileOutlined /> },
  { key: 'messages', label: 'admin.tab.messages', icon: <MessageOutlined /> },
  { key: 'queue', label: 'admin.tab.queue', icon: <OrderedListOutlined /> },
  { key: 'system', label: 'admin.tab.system', icon: <SettingOutlined /> },
];

// Gupt URL par server ye nishan bhejta hai; aam page par nahi hota.
const adminPortal = isAdminPortal();

// "Customer ki tarah dekho" — read-only token ke saath customer ka
// dashboard khulta hai, upar saaf patti ke saath. Ye haal sirf is
// tab ki sessionStorage me rehta hai: localStorage wala admin
// session waise ka waisa bacha rehta hai, aur aam page par iska
// koi nishan nahi padta. Wapas dabane par admin session laut aata hai.
interface ViewAsState {
  token: string;
  customer: { id: string; name: string; email: string; plan: string };
  adminToken: string;
  adminName: string;
  adminEmail: string;
}

const VIEW_AS_STORAGE = 'wapix_view_as';
const ANNOUNCEMENT_DISMISSED = 'wapix_announcement_dismissed';

function loadViewAs(): ViewAsState | null {
  if (!adminPortal) return null;
  try {
    const raw = sessionStorage.getItem(VIEW_AS_STORAGE);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as ViewAsState;
    return parsed?.token && parsed?.adminToken && parsed?.customer ? parsed : null;
  } catch {
    return null;
  }
}

function saveViewAs(state: ViewAsState | null): void {
  try {
    if (state) sessionStorage.setItem(VIEW_AS_STORAGE, JSON.stringify(state));
    else sessionStorage.removeItem(VIEW_AS_STORAGE);
  } catch {
    // sessionStorage band ho to haal sirf is page tak rahega.
  }
}

export default function App() {
  const { t } = useI18n();
  const { message } = AntdApp.useApp();
  const [viewAs, setViewAs] = useState<ViewAsState | null>(() => loadViewAs());
  // Session login se aata hai; purani save key ho to wo bhi chalegi
  // (role 'key') taaki maujooda istemal na toote.
  const [session, setSession] = useState<Session | null>(() => {
    const viewing = loadViewAs();
    if (viewing) {
      return {
        token: viewing.token,
        role: 'customer',
        name: viewing.customer.name,
        email: viewing.customer.email,
      };
    }
    const saved = loadSession();
    // Admin session aam page par kabhi nahi khulta — admin kaam
    // sirf gupt raaste par hai. Wahan ka login yahan pada ho to
    // use yahan istemal nahi karenge.
    if (saved && !(saved.role === 'admin' && !adminPortal)) return saved;
    const key = loadApiKey();
    return key ? { token: key, role: 'key', name: '', email: '' } : null;
  });
  const [checking, setChecking] = useState<boolean>(() => {
    // Read-only view token ki jaanch aam session jaanch se nahi
    // hogi — wo token server ne abhi-abhi diya tha.
    if (loadViewAs()) return false;
    const saved = loadSession();
    // Session token aur API key dono server se jaanch kar hi
    // chalenge. Gupt raaste wali admin key (role admin, token key)
    // session nahi hai, uski jaanch admin kaam se hi hoti hai.
    return (
      !!saved &&
      !(saved.role === 'admin' && !adminPortal) &&
      !(saved.role === 'admin' && !saved.token.startsWith('wxs_'))
    );
  });
  // Session jaanch network/5xx/timeout par atki — session bacha
  // hai, sirf dobara koshish wala parda dikhta hai (neeche).
  const [verifyFailed, setVerifyFailed] = useState(false);
  const [verifyAttempt, setVerifyAttempt] = useState(0);
  const [page, setPage] = useState<string>(() =>
    !loadViewAs() && adminPortal && loadSession()?.role === 'admin' ? 'admin' : 'instances',
  );
  const [adminSection, setAdminSection] = useState('overview');
  // Virtual WhatsApp kis instance ke liye khula hai (null = band).
  const [chatInstance, setChatInstance] = useState<Instance | null>(null);
  // Special Features kis instance ke liye khula hai (null = band).
  const [specialInstance, setSpecialInstance] = useState<Instance | null>(null);
  const [me, setMe] = useState<BillingMe | null>(null);
  const [announcement, setAnnouncement] = useState<Announcement | null>(null);
  const [announcementDismissed, setAnnouncementDismissed] = useState<string>(() => {
    try {
      return sessionStorage.getItem(ANNOUNCEMENT_DISMISSED) ?? '';
    } catch {
      return '';
    }
  });
  // Seva ki asal sthiti — /health se; andaza nahi lagate.
  const [health, setHealth] = useState<'checking' | 'up' | 'down'>('checking');
  // Password badlaav wala modal (sirf asal customer session par).
  const [pwOpen, setPwOpen] = useState(false);
  const [pwCurrent, setPwCurrent] = useState('');
  const [pwNew, setPwNew] = useState('');
  const [pwConfirm, setPwConfirm] = useState('');
  const [pwRevokeKeys, setPwRevokeKeys] = useState(false);
  const [pwBusy, setPwBusy] = useState(false);
  // Maintenance parda: customer API 503 maintenance_mode
  // de to logout nahi hota, ye parda dikhta hai.
  const [maintenance, setMaintenance] = useState(false);
  // Profile (naam badalna) wala modal.
  const [profileOpen, setProfileOpen] = useState(false);
  const [profileName, setProfileName] = useState('');
  const [profileBusy, setProfileBusy] = useState(false);
  const isPhone = useIsPhone();
  const apiKey = session?.token ?? '';
  // Admin menu/page sirf gupt raaste par render hota hai.
  const isAdmin = adminPortal && session?.role === 'admin';

  // Save session asal me chalu hai ya nahi — server se poochh lo.
  // Sirf asal 401 (session khatm/radh) par logout hota hai.
  // Network, timeout ya 5xx par session BACHAA rehta hai aur
  // dobara-koshish wala parda dikhta hai — pehle server ke soye
  // hone ya ek jhatke par bhi customer login page par phenk
  // diya jaata tha aur save session mit jaata tha.
  useEffect(() => {
    if (!checking || !session) return;
    let alive = true;
    const verify =
      session.role === 'key'
        ? authApi.keyLogin(session.token).then((d) => ({
            role: 'key' as const,
            name: d.name,
          }))
        : authApi.me(session.token);
    verify
      .then((d) => {
        if (!alive) return;
        setSession((prev) =>
          prev
            ? {
                ...prev,
                role: d.role === 'key' ? prev.role : d.role,
                name: d.name || prev.name,
              }
            : prev,
        );
        setVerifyFailed(false);
        setChecking(false);
      })
      .catch((e: unknown) => {
        if (!alive) return;
        setChecking(false);
        if (isMaintenanceError(e)) {
          // Maintenance hai — session bacha rahe, parda dikhe.
          setMaintenance(true);
          setVerifyFailed(false);
        } else if ((e as ApiError)?.status === 401) {
          saveSession(null);
          saveApiKey('');
          setSession(null);
          setVerifyFailed(false);
        } else {
          setVerifyFailed(true);
        }
      });
    return () => {
      alive = false;
    };
    // Pehli baar, aur dobara-koshish dabane par phir.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [verifyAttempt]);

  // Kisi bhi customer API se maintenance ki khabar aaye to parda
  // khul jata hai (api.ts ghatna bhejta hai). Admin par kabhi nahi.
  useEffect(() => {
    const onMaintenance = () => {
      if (session && session.role !== 'admin') setMaintenance(true);
    };
    window.addEventListener(MAINTENANCE_EVENT, onMaintenance);
    return () => window.removeEventListener(MAINTENANCE_EVENT, onMaintenance);
  }, [session]);

  const retryVerify = () => {
    setVerifyFailed(false);
    setChecking(true);
    setVerifyAttempt((n) => n + 1);
  };

  const onLogin = (next: Session) => {
    setMaintenance(false);
    saveSession(next);
    if (next.role === 'key') saveApiKey(next.token);
    else saveApiKey('');
    setSession(next);
    setPage(adminPortal && next.role === 'admin' ? 'admin' : 'instances');
  };

  // Admin ne customer ki tarah dekhna chuna — read-only token se
  // customer dashboard kholo, admin session haath me rakho.
  const onViewAs = (result: ViewAsResult) => {
    if (!session || session.role !== 'admin') return;
    const state: ViewAsState = {
      token: result.token,
      customer: result.customer,
      adminToken: session.token,
      adminName: session.name,
      adminEmail: session.email,
    };
    saveViewAs(state);
    setViewAs(state);
    setSession({
      token: result.token,
      role: 'customer',
      name: result.customer.name,
      email: result.customer.email,
    });
    setMe(null);
    setChatInstance(null);
    setSpecialInstance(null);
    setPage('instances');
  };

  const exitViewAs = () => {
    if (!viewAs) return;
    const admin: Session = {
      token: viewAs.adminToken,
      role: 'admin',
      name: viewAs.adminName,
      email: viewAs.adminEmail,
    };
    saveViewAs(null);
    setViewAs(null);
    setChatInstance(null);
    setSpecialInstance(null);
    saveSession(admin);
    setSession(admin);
    setMe(null);
    setPage('admin');
  };

  const onLogout = async () => {
    if (session && session.role !== 'key') {
      await authApi.logout(session.token);
    }
    if (viewAs) {
      await authApi.logout(viewAs.adminToken);
      saveViewAs(null);
      setViewAs(null);
    }
    saveSession(null);
    saveApiKey('');
    setSession(null);
    setMaintenance(false);
    setVerifyFailed(false);
    setMe(null);
    setAnnouncement(null);
    setChatInstance(null);
    setSpecialInstance(null);
    setPage('instances');
  };

  // Maintenance parda khula ho to har 30s me sthiti jaancho;
  // khatm hote hi parda hatakar session dobara jaanch lo.
  useEffect(() => {
    if (!maintenance || !session) return;
    const id = window.setInterval(() => {
      publicStatusApi
        .get()
        .then((d) => {
          if (!d.maintenance_mode) {
            setMaintenance(false);
            retryVerify();
          }
        })
        .catch(() => undefined);
    }, 30_000);
    return () => window.clearInterval(id);
    // retryVerify har render me naya banta hai; parda/session hi asal bandhan hai.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [maintenance, session]);

  const retryMaintenance = () => {
    publicStatusApi
      .get()
      .then((d) => {
        if (!d.maintenance_mode) {
          setMaintenance(false);
          retryVerify();
        }
      })
      .catch(() => retryVerify());
  };

  const onSaveProfile = async () => {
    if (!session) return;
    const name = profileName.trim();
    if (!name) {
      message.warning(t('profile.nameRequired'));
      return;
    }
    setProfileBusy(true);
    try {
      const res = await authApi.updateProfile(session.token, name);
      const nextName = res?.name || name;
      const next = { ...session, name: nextName };
      saveSession(next);
      setSession(next);
      setMe((prev) => (prev ? { ...prev, name: nextName } : prev));
      message.success(t('profile.saved'));
      setProfileOpen(false);
    } catch (e) {
      const codeKey = serverCodeKey((e as ApiError)?.code);
      message.error(codeKey ? t(codeKey) : e instanceof Error ? e.message : t('profile.failed'));
    } finally {
      setProfileBusy(false);
    }
  };

  const onChangePassword = async () => {
    if (!session) return;
    if (pwNew !== pwConfirm) {
      message.error(t('pw.mismatch'));
      return;
    }
    setPwBusy(true);
    try {
      const res = await authApi.changePassword(
        session.token,
        pwCurrent,
        pwNew,
        pwRevokeKeys,
      );
      message.success(t(res.api_keys_revoked > 0 ? 'pw.changedKeys' : 'pw.changed'));
      setPwOpen(false);
      setPwCurrent('');
      setPwNew('');
      setPwConfirm('');
      setPwRevokeKeys(false);
    } catch (e) {
      message.error(e instanceof Error ? e.message : t('pw.failed'));
    } finally {
      setPwBusy(false);
    }
  };

  // Header me customer/plan ki pehchan.
  useEffect(() => {
    if (!apiKey || page === 'admin') {
      setMe(null);
      return;
    }
    let alive = true;
    billingApi
      .me(apiKey)
      .then((d) => alive && setMe(d))
      .catch(() => alive && setMe(null));
    return () => {
      alive = false;
    };
  }, [apiKey, page]);

  // Customer dashboard ki ghoshna patti — active ho tabhi dikhegi.
  // Band karna is tab ki baithak ke liye yaad rehta hai; ghoshna
  // badli to nayi patti phir dikhegi.
  useEffect(() => {
    if (!apiKey || !session || session.role === 'admin' || page === 'admin') {
      setAnnouncement(null);
      return;
    }
    let alive = true;
    announcementApi
      .get(apiKey)
      .then((d) => alive && setAnnouncement(d?.active && (d.title || d.body) ? d : null))
      .catch(() => alive && setAnnouncement(null));
    return () => {
      alive = false;
    };
  }, [apiKey, session, page]);

  const announcementKey = announcement
    ? `${announcement.title}\n${announcement.body}`
    : '';
  const dismissAnnouncement = () => {
    setAnnouncementDismissed(announcementKey);
    try {
      sessionStorage.setItem(ANNOUNCEMENT_DISMISSED, announcementKey);
    } catch {
      // Yaad na rahe to patti agli baar phir dikhegi, bas.
    }
  };

  useEffect(() => {
    let alive = true;
    const check = () => {
      fetch('/health', { signal: AbortSignal.timeout(8000) })
        .then((r) => alive && setHealth(r.ok ? 'up' : 'down'))
        .catch(() => alive && setHealth('down'));
    };
    check();
    const id = window.setInterval(check, 60000);
    return () => {
      alive = false;
      window.clearInterval(id);
    };
  }, []);

  const menuItems = [
    { key: 'instances', icon: <MobileOutlined />, label: t('app.menu.instances') },
    // Messages sirf customer ke liye hai — admin ke paas uska
    // apna Messages hissa pehle se hai.
    ...(isAdmin
      ? []
      : [{ key: 'messages', icon: <MessageOutlined />, label: t('app.menu.messages') }]),
    { key: 'api-keys', icon: <KeyOutlined />, label: t('app.menu.apiKeys') },
    { key: 'webhooks', icon: <ApiOutlined />, label: t('app.menu.webhooks') },
    { key: 'api-docs', icon: <ReadOutlined />, label: t('app.menu.apiDocs') },
  ];
  // Admin hisse chunne par admin page usi hisse par khulta hai.
  const openAdminSection = (section: string) => {
    setAdminSection(section);
    setPage('admin');
  };
  const adminMenuItems = ADMIN_SECTIONS.map((section) => ({
    key: `admin:${section.key}`,
    icon: section.icon,
    label: (
      <MenuLabel checked={page === 'admin' && adminSection === section.key}>
        {t(section.label)}
      </MenuLabel>
    ),
  }));
  // Profile / Change password / Logout header me bikhre nahi
  // rahte — teeno ⋮ dropdown ke alag Account samooh me hain.
  // Phone par ye wahi upar nav wala ⋮ hai,
  // desktop par header ke daayein kinare wala ⋮.
  const accountMenuItems = [
    {
      type: 'group' as const,
      label: (
        <span>
          <UserOutlined /> {t('common.account')}
        </span>
      ),
      children: [
        ...(session?.role === 'customer' && !viewAs
          ? [
              {
                key: 'account:profile',
                icon: <UserOutlined />,
                label: t('common.profile'),
              },
              {
                key: 'account:change-password',
                icon: <LockOutlined />,
                label: t('common.changePassword'),
              },
            ]
          : []),
        {
          key: 'account:logout',
          icon: <LogoutOutlined />,
          label: t('common.logout'),
          danger: true,
        },
      ],
    },
  ];
  const onAccountMenuClick = ({ key }: { key: string }) => {
    if (key === 'account:profile') {
      setProfileName(session?.name || me?.name || '');
      setProfileOpen(true);
    } else if (key === 'account:change-password') {
      setPwOpen(true);
    } else if (key === 'account:logout') {
      void onLogout();
    }
  };
  const current = PAGES[page] ?? PAGES.instances;

  if (checking || verifyFailed) {
    return (
      <div
        style={{
          minHeight: '100vh',
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          justifyContent: 'center',
          gap: 16,
          padding: 16,
          boxSizing: 'border-box',
        }}
      >
        {checking ? (
          <Spin size="large" tip={t('app.checkingLogin')} />
        ) : (
          <>
            <Alert
              type="warning"
              showIcon
              message={t('app.sessionCheckFailedTitle')}
              description={t('app.sessionCheckFailedText')}
              style={{ maxWidth: 480, width: '100%' }}
            />
            <Space wrap size={10}>
              <Button type="primary" onClick={retryVerify}>
                {t('common.retry')}
              </Button>
              <Button icon={<LogoutOutlined />} onClick={onLogout}>
                {t('common.logout')}
              </Button>
              <LanguageSelector />
            </Space>
          </>
        )}
      </div>
    );
  }
  // /docs customer ke API docs hain — bina login khule hain,
  // taaki kharidne se pehle bhi API dekhi ja sake.
  if (window.location.pathname === '/docs' || window.location.pathname === '/docs/') {
    return (
      <Layout style={{ minHeight: '100vh' }}>
        <Header
          className="wx-header"
          style={{
            paddingInline: isPhone ? 16 : 28,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
            flexWrap: 'wrap',
            height: 'auto',
            paddingTop: 8,
            paddingBottom: 8,
          }}
        >
          <BrandLockup subtitle={t('brand.subtitle')} />
          <Space wrap size={10}>
            <LanguageSelector />
            <Button type="primary" href="/dashboard">
              {t('common.openDashboard')}
            </Button>
          </Space>
        </Header>
        <Content
          style={{
            margin: isPhone ? '14px 12px 28px' : '24px 28px 36px',
            maxWidth: 1180,
            width: isPhone ? 'calc(100% - 24px)' : 'calc(100% - 56px)',
            alignSelf: 'center',
            boxSizing: 'border-box',
          }}
        >
          <Suspense fallback={<Spin />}>
            <ApiDocsPage />
          </Suspense>
        </Content>
      </Layout>
    );
  }
  if (maintenance && session && !isAdmin) {
    return (
      <div
        style={{
          minHeight: '100vh',
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          justifyContent: 'center',
          gap: 16,
          padding: 16,
          boxSizing: 'border-box',
        }}
      >
        <Alert
          type="warning"
          showIcon
          icon={<ToolOutlined />}
          message={t('maintenance.title')}
          description={t('maintenance.text')}
          style={{ maxWidth: 520, width: '100%' }}
        />
        <Space wrap size={10}>
          <Button type="primary" onClick={retryMaintenance}>
            {t('common.retry')}
          </Button>
          <Button icon={<LogoutOutlined />} onClick={onLogout}>
            {t('common.logout')}
          </Button>
          <LanguageSelector />
        </Space>
      </div>
    );
  }
  if (!session) {
    return adminPortal ? (
      <Suspense fallback={null}>
        <AdminLoginPage onLogin={onLogin} />
      </Suspense>
    ) : (
      <Suspense fallback={null}>
        <LoginPage onLogin={onLogin} />
      </Suspense>
    );
  }

  return (
    <Layout style={{ minHeight: '100vh' }}>
      <Sider className="wx-sider" width={228} breakpoint="lg" collapsedWidth="0" trigger={null}>
        <div className="wx-brand-block">
          <BrandLockup subtitle={t('brand.subtitle')} />
        </div>
        <Menu
          mode="inline"
          selectedKeys={[
            page === 'virtual-whatsapp' || page === 'special-features'
              ? 'instances'
              : page,
          ]}
          onClick={({ key }) => setPage(key)}
          items={menuItems}
        />
        {isAdmin && (
          <>
            <div className="wx-nav-label">{t('common.admin')}</div>
            <Menu
                  mode="inline"
              selectedKeys={page === 'admin' ? [`admin:${adminSection}`] : []}
              onClick={({ key }) => openAdminSection(key.replace('admin:', ''))}
              items={adminMenuItems}
            />
          </>
        )}
        <div className="wx-sider-foot">
          <span>
            <span
              className="wx-live-dot"
              style={{
                background:
                  health === 'up' ? '#35c26e' : health === 'down' ? '#e5534b' : '#8fa9ae',
              }}
            />
            {health === 'up'
              ? t('app.serviceUp')
              : health === 'down'
                ? t('app.serviceDown')
                : t('app.serviceChecking')}
          </span>
        </div>
      </Sider>
      <Layout>
        {/* Upar wala hissa chipka rehta hai: header
            aur phone nav scroll nahi hote, neeche ka content unke
            neeche scroll hota hai. */}
        <div className="wx-sticky-top">
        <Header
          className="wx-header"
          style={{
            paddingInline: isPhone ? 16 : 28,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
            flexWrap: 'wrap',
            height: 'auto',
            paddingTop: isPhone ? 7 : 10,
            paddingBottom: isPhone ? 7 : 10,
          }}
        >
          {/* Phone par sidebar band rehta hai, isliye logo header me
              aata hai — page ka naam neeche nav tab
              me pehle se hai, shirshak dohra nahi hota. Desktop par
              logo sidebar me hai, header me page shirshak rehta hai. */}
          {isPhone ? (
            <BrandLockup compact subtitle={t('brand.subtitle')} />
          ) : (
            <div style={{ minWidth: 0 }}>
              <div className="wx-page-title">{t(current.title)}</div>
              <div className="wx-page-sub">{t(current.sub)}</div>
            </div>
          )}
          <Space wrap size={10}>
            <LanguageSelector />
            {!isPhone && (
              <Dropdown
                trigger={['click']}
                placement="bottomRight"
                menu={{ onClick: onAccountMenuClick, items: accountMenuItems }}
              >
                <Button icon={<EllipsisOutlined />} aria-label={t('common.more')} />
              </Dropdown>
            )}
          </Space>
        </Header>
        {isPhone && (
          // Phone par sidebar band rehta hai, isliye page badalne ka
          // menu upar aa jata hai. Daayein kinare wala ⋮ wahi purani
          // jagah hai — baaki page aur (admin ho to) admin ke hisse
          // usi ek dropdown me aate hain, doosra ⋮ nahi banta.
          <nav className="wx-phone-nav" aria-label={t('app.workspace')}>
            {menuItems.slice(0, 3).map((item) => (
              <button
                key={item.key}
                type="button"
                className={`wx-phone-nav-item${
                  page === item.key ||
                  (item.key === 'instances' &&
                    (page === 'virtual-whatsapp' || page === 'special-features'))
                    ? ' wx-phone-nav-item-active'
                    : ''
                }`}
                onClick={() => setPage(item.key)}
              >
                {item.icon}
                <span>{item.label}</span>
              </button>
            ))}
            <Dropdown
              trigger={['click']}
              placement="bottomRight"
              menu={{
                selectable: true,
                selectedKeys:
                  page === 'admin' ? [`admin:${adminSection}`] : [page],
                onClick: ({ key }) => {
                  if (key.startsWith('account:')) {
                    onAccountMenuClick({ key });
                  } else if (key.startsWith('admin:')) {
                    openAdminSection(key.replace('admin:', ''));
                  } else {
                    setPage(key);
                  }
                },
                items: [
                  ...menuItems.slice(3),
                  ...(isAdmin
                    ? [
                        { type: 'divider' as const },
                        {
                          type: 'group' as const,
                          label: (
                            <span>
                              <SafetyCertificateOutlined /> {t('common.admin')}
                            </span>
                          ),
                          children: adminMenuItems,
                        },
                      ]
                    : []),
                  { type: 'divider' as const },
                  ...accountMenuItems,
                ],
              }}
            >
              <button
                type="button"
                className={`wx-phone-nav-more${
                  page === 'webhooks' || page === 'api-docs' || page === 'admin'
                    ? ' wx-phone-nav-item-active'
                    : ''
                }`}
                aria-label={t('common.more')}
              >
                <EllipsisOutlined />
              </button>
            </Dropdown>
          </nav>
        )}
        </div>
        {viewAs && (
          // Read-only patti — har page par saaf dikhe ki ye admin
          // ki nazar hai, customer ka asal login nahi.
          <div className="wx-viewas-banner" role="status">
            <Space wrap size={10}>
              <Tag color="gold" style={{ marginInlineEnd: 0, fontWeight: 700 }}>
                {t('app.viewAs.banner')}
              </Tag>
              <span>{t('app.viewAs.viewing', { name: viewAs.customer.name })}</span>
            </Space>
            <Button size="small" type="primary" onClick={exitViewAs}>
              {t('app.viewAs.back')}
            </Button>
          </div>
        )}
        <Content
          style={{
            margin: isPhone ? '10px 12px 28px' : '18px 28px 36px',
            maxWidth: 1180,
            width: isPhone ? 'calc(100% - 24px)' : 'calc(100% - 56px)',
            alignSelf: 'center',
            boxSizing: 'border-box',
          }}
        >
          {announcement && announcementKey !== announcementDismissed && page !== 'admin' && (
            <Alert
              type="info"
              showIcon
              closable
              onClose={dismissAnnouncement}
              message={announcement.title || announcement.body}
              description={announcement.title ? announcement.body : undefined}
              style={{ marginBottom: 16 }}
            />
          )}
          {page === 'instances' && !isAdmin && !viewAs && (
            <Suspense fallback={null}>
              <OnboardingChecklist
                apiKey={apiKey}
                customerKey={me?.id ?? session.email}
                onNavigate={setPage}
              />
            </Suspense>
          )}
          <Suspense fallback={<Spin />}>
            {page === 'admin' && isAdmin ? (
              <AdminPage apiKey={apiKey} section={adminSection} onViewAs={onViewAs} />
            ) : page === 'messages' && !isAdmin ? (
              <MessagesPage apiKey={apiKey} />
            ) : page === 'api-keys' ? (
              <ApiKeysPage apiKey={apiKey} />
            ) : page === 'webhooks' ? (
              <WebhooksPage apiKey={apiKey} />
            ) : page === 'api-docs' ? (
              <ApiDocsPage initialKey={session.role === 'key' ? apiKey : ''} />
            ) : page === 'special-features' && specialInstance ? (
              <SpecialFeaturesPage
                key={specialInstance.id}
                apiKey={apiKey}
                instance={specialInstance}
                readOnly={viewAs !== null}
                onBack={() => setPage('instances')}
              />
            ) : page === 'virtual-whatsapp' && chatInstance ? (
              <VirtualWhatsAppPage
                key={chatInstance.id}
                apiKey={apiKey}
                instance={chatInstance}
                readOnly={viewAs !== null}
                onBack={() => setPage('instances')}
              />
            ) : (
              <InstancesPage
                apiKey={apiKey}
                readOnly={viewAs !== null}
                onOpenVirtualWhatsApp={(inst) => {
                  setChatInstance(inst);
                  setPage('virtual-whatsapp');
                }}
                onOpenSpecialFeatures={(inst) => {
                  setSpecialInstance(inst);
                  setPage('special-features');
                }}
              />
            )}
          </Suspense>
          <div
            style={{
              marginTop: 28,
              paddingTop: 14,
              borderTop: '1px solid #dbe4e7',
              display: 'flex',
              justifyContent: 'space-between',
              flexWrap: 'wrap',
              gap: 8,
              fontSize: 12,
              color: '#5c6f76',
            }}
          >
            <span>
              <a href="/landing/legal/terms.html" target="_blank" rel="noreferrer">
                {t('login.terms')}
              </a>
              {' · '}
              <a href="/landing/legal/privacy-policy.html" target="_blank" rel="noreferrer">
                {t('login.privacy')}
              </a>
            </span>
            <span>{t('common.onlyOptIn')}</span>
          </div>
        </Content>
      </Layout>
      <Modal
        title={t('common.profile')}
        open={profileOpen}
        onCancel={() => setProfileOpen(false)}
        onOk={onSaveProfile}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        confirmLoading={profileBusy}
        okButtonProps={{ disabled: !profileName.trim() }}
        width="min(520px, calc(100vw - 32px))"
        destroyOnClose
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 14 }}>
            <ProfilePhotoAvatar
              cacheKey={`customer:${me?.id ?? session.email ?? 'me'}`}
              name={profileName || session.name || 'W'}
              size={56}
              connected
              hasPhoto={!!me?.has_profile_photo}
              photoVersion={me?.profile_photo_updated_at}
              editable
              loadPhoto={() => authApi.fetchMyProfilePhoto(session.token)}
              uploadPhoto={(file) => authApi.uploadMyProfilePhoto(session.token, file)}
              removePhoto={() => authApi.removeMyProfilePhoto(session.token)}
              onChanged={(result) =>
                setMe((prev) =>
                  prev
                    ? {
                        ...prev,
                        has_profile_photo: result.has_profile_photo,
                        profile_photo_updated_at: result.profile_photo_updated_at,
                      }
                    : prev,
                )
              }
            />
            <div>
              <div style={{ fontWeight: 600 }}>{t('photo.title')}</div>
              <div style={{ fontSize: 12, color: '#5c6f76' }}>{t('photo.change')}</div>
            </div>
          </div>
          <div>
            <div style={{ marginBottom: 6, fontWeight: 600 }}>{t('profile.nameLabel')}</div>
            <Input
              placeholder={t('profile.namePlaceholder')}
              value={profileName}
              onChange={(e) => setProfileName(e.target.value)}
              autoComplete="name"
              onPressEnter={onSaveProfile}
            />
          </div>
          {session.email && (
            <div style={{ fontSize: 13, color: '#5c6f76' }}>
              {t('login.email')}: {session.email}
            </div>
          )}
          <div style={{ fontSize: 12, color: '#5c6f76' }}>{t('profile.help')}</div>
        </Space>
      </Modal>
      <Modal
        className="wx-risk-modal"
        title={t('common.changePassword')}
        open={pwOpen}
        onCancel={() => setPwOpen(false)}
        onOk={onChangePassword}
        okText={t('common.changePassword')}
        cancelText={t('common.cancel')}
        confirmLoading={pwBusy}
        okButtonProps={{ disabled: !pwCurrent || pwNew.length < 8 || !pwConfirm }}
        destroyOnClose
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Input.Password
            placeholder={t('pw.current')}
            value={pwCurrent}
            onChange={(e) => setPwCurrent(e.target.value)}
            autoComplete="current-password"
          />
          <Input.Password
            placeholder={t('pw.new')}
            value={pwNew}
            onChange={(e) => setPwNew(e.target.value)}
            autoComplete="new-password"
          />
          <Input.Password
            placeholder={t('pw.confirm')}
            value={pwConfirm}
            onChange={(e) => setPwConfirm(e.target.value)}
            autoComplete="new-password"
            onPressEnter={onChangePassword}
          />
          <Checkbox
            checked={pwRevokeKeys}
            onChange={(e) => setPwRevokeKeys(e.target.checked)}
          >
            <span className="wx-risk-text">{t('pw.revokeKeys')}</span>
          </Checkbox>
          <div style={{ fontSize: 12, color: '#5c6f76' }}>{t('pw.revokeKeysHelp')}</div>
        </Space>
      </Modal>
    </Layout>
  );
}
