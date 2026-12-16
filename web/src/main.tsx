import React from 'react';
import ReactDOM from 'react-dom/client';
import { App, ConfigProvider } from 'antd';
import enUS from 'antd/locale/en_US';
import hiIN from 'antd/locale/hi_IN';
import zhCN from 'antd/locale/zh_CN';
import RootApp from './App';
import { brand } from './brand';
import { LanguageProvider, useI18n, type Lang } from './i18n';
import { installPressFeedback } from './ripple';
import './styles.css';

// Dabane par teal ripple + halka scale (ripple.ts).
installPressFeedback();

// WapiX theme — ek hi rang-parivar poori jagah (brand.tsx).
// Gehra teal bharose ke liye, amber sirf chhoti pehchan ke liye.
// Ant Design ke apne shabd (table, modal, date picker) bhi
// chuni hui bhasha me aate hain.
const ANTD_LOCALE: Record<Lang, typeof enUS> = {
  en: enUS,
  hi: hiIN,
  zh: zhCN,
};

function ThemedApp() {
  const { lang } = useI18n();
  return (
    <ConfigProvider
      locale={ANTD_LOCALE[lang]}
      wave={{ disabled: true }}
      theme={{
        token: {
          colorPrimary: brand.primary,
          colorPrimaryHover: brand.primaryHover,
          colorInfo: brand.primary,
          colorSuccess: brand.success,
          colorWarning: brand.warning,
          colorError: brand.danger,
          colorText: brand.text,
          colorTextSecondary: brand.muted,
          colorBorder: brand.border,
          colorBorderSecondary: '#e7edef',
          colorBgLayout: brand.bg,
          colorBgContainer: '#ffffff',
          borderRadius: 8,
          borderRadiusLG: 12,
          controlHeight: 36,
          fontSize: 14,
          fontFamily:
            "-apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, 'Noto Sans', 'Noto Sans Devanagari', 'PingFang SC', 'Microsoft YaHei', sans-serif",
          fontFamilyCode:
            "ui-monospace, SFMono-Regular, Menlo, Consolas, 'Liberation Mono', monospace",
        },
        components: {
          Button: { fontWeight: 600, primaryShadow: 'none', defaultShadow: 'none' },
          Card: { paddingLG: 20 },
          Table: { cellPaddingBlock: 12, cellPaddingInline: 16, headerBorderRadius: 0 },
          Menu: { itemBorderRadius: 8 },
          Tag: { defaultBg: '#eef3f4' },
          Input: { activeShadow: '0 0 0 3px rgba(14, 124, 134, 0.14)' },
          Select: { activeOutlineColor: 'rgba(14, 124, 134, 0.14)' },
        },
      }}
    >
      <App>
        <RootApp />
      </App>
    </ConfigProvider>
  );
}

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <LanguageProvider>
      <ThemedApp />
    </LanguageProvider>
  </React.StrictMode>,
);
