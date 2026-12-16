import type { ReactNode } from 'react';
import logoFull from './assets/logo.png';
import logoDark from './assets/logo-dark.png';

// WapiX brand pehchan — logo-mark aur rang yahin se aate hain,
// taaki dashboard aur landing ek hi parivar lagein.
// Rang: gehra teal (bharosa) + garam amber ki chhoti pehchan.
// WhatsApp ke hare ki nakal jaan-bujh kar nahi hai.

export const brand = {
  ink: '#0b2a30', // sabse gehra teal — sidebar, headline
  inkSoft: '#10363e',
  primary: '#0e7c86', // mukhya action rang
  primaryHover: '#0a6670',
  primarySoft: '#e3f2f3', // halka teal prishth
  accent: '#e8a33d', // amber — sirf chhoti pehchan ke liye
  bg: '#f2f5f6',
  border: '#dbe4e7',
  text: '#16282d',
  muted: '#5c6f76',
  success: '#1c7c4d',
  warning: '#b7791f',
  danger: '#b42318',
};

// Logo: baingani + peela "W" nishan aur "Wapix" naam.
// Transparent PNG assets/ me hai — poora roop aur gehre
// prishth wala roop (naam safed).

// subtitle caller t('brand.subtitle') se deta hai — yahan
// hardcoded English nahi, aur brand.tsx i18n import bhi nahi
// kar sakta (i18n yahin se OptionLabel leta hai — circular).
// Naam logo me hi hai, isliye side me alag se naam nahi likhte;
// neeche sirf chhoti tagline rehti hai.
export function BrandLockup({
  dark = false,
  subtitle,
  compact = false,
}: {
  dark?: boolean;
  subtitle: string;
  compact?: boolean;
}) {
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 1, minWidth: 0 }}>
      <img
        src={dark ? logoDark : logoFull}
        alt="Wapix"
        style={{ height: compact ? 26 : 30, width: 'auto', display: 'block', alignSelf: 'flex-start' }}
      />
      <div
        style={{
          fontSize: compact ? 10.5 : 11,
          lineHeight: 1.2,
          color: dark ? '#9db8bd' : brand.muted,
          whiteSpace: 'nowrap',
        }}
      >
        {subtitle}
      </div>
    </div>
  );
}

// Menu/dropdown/select ke har vikalp ke saamne ek hi andaaz ka
// icon — ek parivar, ek aakaar (16px stambh), seedh me laga.
// Chune hue vikalp par daayein kinare ✓ nishan aata hai, jaise
// admin dropdown me hai. Har jagah yahi do helper istemal honge.
export function OptionLabel({
  icon,
  children,
  checked = false,
}: {
  icon: ReactNode;
  children: ReactNode;
  checked?: boolean;
}) {
  return (
    <span className="wx-opt-label">
      <span className="wx-opt-icon">{icon}</span>
      <span className="wx-opt-text">{children}</span>
      {checked && <span className="wx-opt-check">✓</span>}
    </span>
  );
}

// Menu item ka label — icon menu ke apne stambh me aata hai,
// yahan sirf shabd aur chune hue par ✓ nishan.
export function MenuLabel({
  children,
  checked = false,
}: {
  children: ReactNode;
  checked?: boolean;
}) {
  return (
    <span className="wx-menu-label">
      <span className="wx-opt-text">{children}</span>
      {checked && <span className="wx-opt-check">✓</span>}
    </span>
  );
}

