import { useEffect, useState } from 'react';
import { Alert, Button, Checkbox, Form, Input, Segmented } from 'antd';
import { authApi, publicStatusApi, type ApiError, type AuthResult, type PublicStatus, type Session } from '../api';
import { BrandLockup, brand } from '../brand';
import { LanguageSelector, serverCodeKey, useI18n, type MessageKey } from '../i18n';

// Login page — sirf customer ke raaste: login, naya account
// (signup), aur apni API key. Yahan kisi aur raaste ka koi nishan
// nahi hai.
type Mode = 'login' | 'signup' | 'key';

// Google ka "G" nishan asal rangon me (button ke liye).
function GoogleMark() {
  return (
    <svg width="18" height="18" viewBox="0 0 48 48" aria-hidden="true">
      <path fill="#FFC107" d="M43.6 20.1H42V20H24v8h11.3C33.7 32.7 29.2 36 24 36c-6.6 0-12-5.4-12-12s5.4-12 12-12c3.1 0 5.9 1.2 8 3l5.7-5.7C34.3 6.1 29.3 4 24 4 13 4 4 13 4 24s9 20 20 20 20-9 20-20c0-1.3-.1-2.6-.4-3.9z"/>
      <path fill="#FF3D00" d="M6.3 14.7l6.6 4.8C14.7 15.1 19 12 24 12c3.1 0 5.9 1.2 8 3l5.7-5.7C34.3 6.1 29.3 4 24 4 16.3 4 9.7 8.3 6.3 14.7z"/>
      <path fill="#4CAF50" d="M24 44c5.2 0 9.9-2 13.4-5.2l-6.2-5.2C29.2 35.1 26.7 36 24 36c-5.2 0-9.6-3.3-11.3-7.9l-6.5 5C9.5 39.6 16.2 44 24 44z"/>
      <path fill="#1976D2" d="M43.6 20.1H42V20H24v8h11.3c-.8 2.3-2.3 4.3-4.1 5.6l6.2 5.2C36.9 39.2 44 34 44 24c0-1.3-.1-2.6-.4-3.9z"/>
    </svg>
  );
}

const MODE_TEXT: Record<Mode, { title: MessageKey; sub: MessageKey; submit: MessageKey }> = {
  login: { title: 'login.login.title', sub: 'login.login.sub', submit: 'login.login.submit' },
  signup: { title: 'login.signup.title', sub: 'login.signup.sub', submit: 'login.signup.submit' },
  key: { title: 'login.key.title', sub: 'login.key.sub', submit: 'login.key.submit' },
};

export default function LoginPage({
  onLogin,
}: {
  onLogin: (session: Session) => void;
}) {
  const { t } = useI18n();
  const [mode, setMode] = useState<Mode>('login');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // Seva-sthiti: signup band / maintenance pehle se
  // dikhe. Fetch fail ho to null rehta hai aur page aam roop se
  // chalta hai — sthiti na milna login ko roke nahi.
  const [status, setStatus] = useState<PublicStatus | null>(null);
  const text = MODE_TEXT[mode];

  // Google callback dashboard par fragment me token (ya galti
  // code) lekar aata hai. Fragment server tak jaata nahi; padhte
  // hi URL se mita dete hain taaki history me na rahe.
  useEffect(() => {
    const hash = window.location.hash.replace(/^#/, '');
    if (!hash) return;
    const params = new URLSearchParams(hash);
    const token = params.get('google_token');
    const googleError = params.get('google_error');
    if (!token && !googleError) return;
    window.history.replaceState(null, '', window.location.pathname + window.location.search);
    if (token) {
      onLogin({
        token,
        role: 'customer',
        name: params.get('name') ?? '',
        email: params.get('email') ?? '',
      });
      return;
    }
    const keys: Record<string, MessageKey> = {
      google_cancelled: 'login.googleCancelled',
      google_email_unverified: 'login.googleEmailUnverified',
      google_email_taken: 'login.googleEmailTaken',
      google_signup_closed: 'login.signupClosedText',
      maintenance_mode: 'login.maintenanceText',
    };
    setError(t(keys[googleError ?? ''] ?? 'login.googleFailed'));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    let alive = true;
    publicStatusApi
      .get()
      .then((d) => alive && setStatus(d))
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, []);

  const signupClosed = status !== null && !status.signup_enabled;
  const maintenance = status?.maintenance_mode === true;

  const finish = (result: AuthResult) => {
    onLogin({
      token: result.session_token,
      role: result.role,
      name: result.name,
      email: result.email,
    });
  };

  const onFinish = async (values: {
    name?: string;
    email?: string;
    password?: string;
    key?: string;
  }) => {
    setError('');
    setBusy(true);
    try {
      if (mode === 'key') {
        const key = (values.key ?? '').trim();
        if (!key) throw new Error(t('login.enterKey'));
        // Server par jaanch pehle — galat key par yahin ruk jayega.
        const checked = await authApi.keyLogin(key);
        onLogin({ token: key, role: 'key', name: checked.name, email: '' });
        return;
      }
      const email = (values.email ?? '').trim();
      const password = values.password ?? '';
      if (mode === 'signup') {
        finish(await authApi.signup((values.name ?? '').trim(), email, password));
      } else {
        finish(await authApi.login(email, password));
      }
    } catch (e) {
      // Pehchan code se: maintenance_mode / signup_disabled ka
      // sandesh apni bhasha me, baaki server ka sandesh jaisa hai.
      const codeKey = serverCodeKey((e as ApiError)?.code);
      if (codeKey) {
        setError(t(codeKey));
        if ((e as ApiError)?.code === 'maintenance_mode') {
          setStatus((prev) => ({
            signup_enabled: prev?.signup_enabled ?? true,
            maintenance_mode: true,
          }));
        }
        if ((e as ApiError)?.code === 'signup_disabled') {
          setStatus((prev) => ({
            signup_enabled: false,
            maintenance_mode: prev?.maintenance_mode ?? false,
          }));
        }
      } else {
        setError(e instanceof Error ? e.message : t('login.failed'));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="wx-login" style={{ gridTemplateColumns: '1fr' }}>
      <div className="wx-login-form-wrap">
        <div className="wx-login-card">
          <div style={{ marginBottom: 18 }}>
            <BrandLockup subtitle={t('brand.subtitle')} />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 14 }}>
            <LanguageSelector />
          </div>
          <Segmented
            block
            value={mode}
            onChange={(v) => {
              setMode(v as Mode);
              setError('');
            }}
            options={[
              { value: 'login', label: t('login.tab.login') },
              { value: 'signup', label: t('login.tab.signup') },
              { value: 'key', label: t('login.tab.key') },
            ]}
            style={{ marginBottom: 22 }}
          />
          <h2 style={{ margin: '0 0 4px', fontSize: 22, color: brand.ink }}>{t(text.title)}</h2>
          <p style={{ margin: '0 0 20px', color: brand.muted }}>{t(text.sub)}</p>

          {status?.google_enabled && mode !== 'key' && !maintenance && (
            <>
              <Button
                block
                size="large"
                icon={<GoogleMark />}
                href="/api/v1/auth/google/start"
                style={{
                  height: 44,
                  fontSize: 15,
                  fontWeight: 600,
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  gap: 10,
                }}
              >
                {t('login.google')}
              </Button>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 12,
                  margin: '16px 0',
                  color: brand.muted,
                  fontSize: 13,
                }}
              >
                <span style={{ flex: 1, borderTop: `1px solid ${brand.border}` }} />
                {t('login.or')}
                <span style={{ flex: 1, borderTop: `1px solid ${brand.border}` }} />
              </div>
            </>
          )}

          {maintenance && (
            <Alert
              type="warning"
              showIcon
              message={t('login.maintenanceTitle')}
              description={t('login.maintenanceText')}
              style={{ marginBottom: 16 }}
            />
          )}

          {error && (
            <Alert type="error" showIcon message={error} style={{ marginBottom: 16 }} />
          )}

          {mode === 'signup' && signupClosed ? (
            <Alert
              type="info"
              showIcon
              message={t('login.signupClosedTitle')}
              description={t('login.signupClosedText')}
              style={{ marginBottom: 16 }}
            />
          ) : (
          <Form layout="vertical" onFinish={onFinish} requiredMark={false} size="large">
            {mode === 'signup' && (
              <Form.Item
                name="name"
                label={t('login.companyName')}
                rules={[{ required: true, message: t('login.companyNameRequired') }]}
              >
                <Input placeholder={t('login.companyPlaceholder')} autoComplete="organization" />
              </Form.Item>
            )}
            {mode !== 'key' && (
              <>
                <Form.Item
                  name="email"
                  label={t('login.email')}
                  rules={[
                    { required: true, message: t('login.emailRequired') },
                    { type: 'email', message: t('login.emailInvalid') },
                  ]}
                >
                  <Input
                   
                    placeholder={t('login.emailPlaceholder')}
                    autoComplete="email"
                    inputMode="email"
                  />
                </Form.Item>
                <Form.Item
                  name="password"
                  label={t('login.password')}
                  rules={[
                    { required: true, message: t('login.passwordRequired') },
                    ...(mode === 'signup'
                      ? [{ min: 8, message: t('login.passwordMin') }]
                      : []),
                  ]}
                >
                  <Input.Password
                   
                    placeholder={mode === 'signup' ? t('login.passwordPlaceholderNew') : t('login.passwordPlaceholder')}
                    autoComplete={mode === 'signup' ? 'new-password' : 'current-password'}
                  />
                </Form.Item>
              </>
            )}
            {mode === 'key' && (
              <Form.Item
                name="key"
                label={t('login.apiKey')}
                rules={[{ required: true, message: t('login.keyRequired') }]}
              >
                <Input.Password
                 
                  placeholder="wapix_..."
                  autoComplete="off"
                />
              </Form.Item>
            )}
            {mode === 'signup' && (
              <Form.Item
                name="agree"
                valuePropName="checked"
                rules={[
                  {
                    validator: (_, value) =>
                      value ? Promise.resolve() : Promise.reject(new Error(t('login.agreeRequired'))),
                  },
                ]}
              >
                <Checkbox>
                  {t('login.agreeBefore')}{' '}
                  <a href="/landing/legal/terms.html" target="_blank" rel="noreferrer" onClick={(e) => e.stopPropagation()}>
                    {t('login.terms')}
                  </a>{' '}
                  {t('login.and')}{' '}
                  <a href="/landing/legal/privacy-policy.html" target="_blank" rel="noreferrer" onClick={(e) => e.stopPropagation()}>
                    {t('login.privacy')}
                  </a>
                </Checkbox>
              </Form.Item>
            )}
            <Button
              type="primary"
              htmlType="submit"
              block
              loading={busy}
              style={{ height: 44, fontSize: 15, marginTop: 4 }}
            >
              {t(text.submit)}
            </Button>
          </Form>
          )}

          {mode === 'login' && (
            <p style={{ margin: '14px 0 0', fontSize: 13, color: brand.muted, lineHeight: 1.55 }}>
              {t('login.forgotPassword')}
            </p>
          )}

          <div style={{ marginTop: 18, fontSize: 13, color: brand.muted, textAlign: 'center' }}>
            {mode === 'login' && (
              <>
                {t('login.noAccount')}{' '}
                <a onClick={() => setMode('signup')}>{t('login.createAccount')}</a>
              </>
            )}
            {mode === 'signup' && (
              <>
                {t('login.haveAccount')} <a onClick={() => setMode('login')}>{t('login.loginLink')}</a>
              </>
            )}
            {mode === 'key' && (
              <>
                {t('login.emailLoginQ')} <a onClick={() => setMode('login')}>{t('login.goLogin')}</a>
              </>
            )}
          </div>

          <div
            style={{
              marginTop: 16,
              paddingTop: 14,
              borderTop: `1px solid ${brand.border}`,
              fontSize: 12.5,
              color: brand.muted,
              textAlign: 'center',
            }}
          >
            <a href="/landing/legal/terms.html" target="_blank" rel="noreferrer">
              {t('login.terms')}
            </a>
            {' · '}
            <a href="/landing/legal/privacy-policy.html" target="_blank" rel="noreferrer">
              {t('login.privacy')}
            </a>
            {' · '}
            <a href="/landing/legal/refund-policy.html" target="_blank" rel="noreferrer">
              {t('login.refund')}
            </a>
          </div>
        </div>
      </div>
    </div>
  );
}
