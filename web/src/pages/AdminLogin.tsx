import { useState } from 'react';
import { Alert, Button, Form, Input, Segmented } from 'antd';
import { KeyOutlined, LockOutlined, LoginOutlined, MailOutlined } from '@ant-design/icons';
import { authApi, type Session } from '../api';
import { BrandLockup, brand } from '../brand';
import { LanguageSelector, useI18n } from '../i18n';

// Admin login page — ye sirf gupt URL par khulta hai (server wahi
// par admin nishan bhejta hai). Aam login page se yahan aane ka
// koi link ya nishan nahi hai. Gupt shabd URL se aata hai; code
// me kahin likha nahi hai.
type Mode = 'login' | 'key';

export default function AdminLoginPage({
  onLogin,
}: {
  onLogin: (session: Session) => void;
}) {
  const { t } = useI18n();
  const seg = window.location.pathname.split('/').filter(Boolean)[0] ?? '';
  const [mode, setMode] = useState<Mode>('login');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const onFinish = async (values: {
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
        const checked = await authApi.adminKeyLogin(seg, key);
        onLogin({
          token: key,
          role: 'admin',
          name: checked.name,
          email: '',
        });
        return;
      }
      const result = await authApi.adminLogin(
        seg,
        (values.email ?? '').trim(),
        values.password ?? '',
      );
      onLogin({
        token: result.session_token,
        role: 'admin',
        name: result.name,
        email: result.email,
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : t('login.failed'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="wx-login">
      <div className="wx-login-brand">
        <BrandLockup subtitle={t('brand.subtitle')} />
        <div className="wx-login-brand-text">
          <h1>{t('adminLogin.brandTitle')}</h1>
          <p>{t('adminLogin.brandText')}</p>
          <ul>
            <li>{t('adminLogin.bullet1')}</li>
            <li>{t('adminLogin.bullet2')}</li>
            <li>{t('adminLogin.bullet3')}</li>
          </ul>
        </div>
        <div className="wx-login-brand-foot">WapiX</div>
      </div>

      <div className="wx-login-form-wrap">
        <div className="wx-login-card">
          <div className="wx-login-brand-mobile">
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
              { value: 'login', icon: <LoginOutlined />, label: t('login.tab.login') },
              { value: 'key', icon: <KeyOutlined />, label: t('adminLogin.tab.key') },
            ]}
            style={{ marginBottom: 22 }}
          />
          <h2 style={{ margin: '0 0 4px', fontSize: 22, color: brand.ink }}>
            {t('adminLogin.title')}
          </h2>
          <p style={{ margin: '0 0 20px', color: brand.muted }}>
            {mode === 'login' ? t('adminLogin.subLogin') : t('adminLogin.subKey')}
          </p>

          {error && (
            <Alert type="error" showIcon message={error} style={{ marginBottom: 16 }} />
          )}

          <Form layout="vertical" onFinish={onFinish} requiredMark={false} size="large">
            {mode === 'login' && (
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
                    prefix={<MailOutlined />}
                    placeholder={t('login.emailPlaceholder')}
                    autoComplete="email"
                    inputMode="email"
                  />
                </Form.Item>
                <Form.Item
                  name="password"
                  label={t('login.password')}
                  rules={[{ required: true, message: t('login.passwordRequired') }]}
                >
                  <Input.Password
                    prefix={<LockOutlined />}
                    placeholder={t('login.passwordPlaceholder')}
                    autoComplete="current-password"
                  />
                </Form.Item>
              </>
            )}
            {mode === 'key' && (
              <Form.Item
                name="key"
                label={t('adminLogin.key')}
                rules={[{ required: true, message: t('login.keyRequired') }]}
              >
                <Input.Password
                  prefix={<KeyOutlined />}
                  placeholder={t('adminLogin.keyPlaceholder')}
                  autoComplete="off"
                />
              </Form.Item>
            )}
            <Button
              type="primary"
              htmlType="submit"
              block
              loading={busy}
              style={{ height: 44, fontSize: 15, marginTop: 4 }}
            >
              {t('adminLogin.open')}
            </Button>
          </Form>
        </div>
      </div>
    </div>
  );
}
