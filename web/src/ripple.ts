// Dabane ka asar — brand teal ripple + halka scale.
// Phone browser ka purana tap-highlight styles.css me band hai;
// uski jagah ye naram leher dabane ki jagah se phailti hai.
// Ant Design ka apna wave main.tsx me band hai, taaki dohra asar na ho.

const PRESSABLE =
  '.ant-btn, .ant-menu-item, .ant-segmented-item, .ant-tabs-tab, ' +
  '.ant-dropdown-menu-item, .ant-select-item-option, .wx-doc-op-head, ' +
  '.ant-checkbox-wrapper, .ant-radio-button-wrapper, .ant-switch, ' +
  '.wx-phone-nav-item, .wx-phone-nav-more, .wx-chat-item';

// Gehre/teal prishth par halki safed leher, baaki jagah teal leher.
const DARK_HOST =
  '.ant-btn-primary, .ant-menu-item-selected, .wx-sider .ant-menu-item';

let installed = false;

export function installPressFeedback() {
  if (installed || typeof document === 'undefined') return;
  installed = true;

  document.addEventListener(
    'pointerdown',
    (event) => {
      if (event.button !== undefined && event.button !== 0) return;
      const target = event.target as Element | null;
      const host = target?.closest?.(PRESSABLE) as HTMLElement | null;
      if (!host) return;
      if (
        host.classList.contains('ant-btn-disabled') ||
        host.classList.contains('ant-menu-item-disabled') ||
        host.getAttribute('aria-disabled') === 'true' ||
        (host as HTMLButtonElement).disabled
      ) {
        return;
      }
      if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;

      host.classList.add('wx-press', 'wx-pressed');
      const release = () => host.classList.remove('wx-pressed');
      window.addEventListener('pointerup', release, { once: true });
      window.addEventListener('pointercancel', release, { once: true });
      host.addEventListener('pointerleave', release, { once: true });

      const rect = host.getBoundingClientRect();
      const size = Math.max(rect.width, rect.height) * 2.2;
      const ripple = document.createElement('span');
      ripple.className = host.matches(DARK_HOST)
        ? 'wx-ripple wx-ripple-light'
        : 'wx-ripple';
      ripple.style.width = ripple.style.height = `${size}px`;
      ripple.style.left = `${event.clientX - rect.left - size / 2}px`;
      ripple.style.top = `${event.clientY - rect.top - size / 2}px`;
      host.appendChild(ripple);
      window.setTimeout(() => ripple.remove(), 560);
    },
    { passive: true },
  );
}
