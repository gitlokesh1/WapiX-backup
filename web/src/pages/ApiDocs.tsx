import { useEffect, useMemo, useState } from 'react';
import { Button, Input, Space, Spin, message } from 'antd';
import {
  CheckOutlined,
  CopyOutlined,
  DownOutlined,
  LockOutlined,
  RightOutlined,
} from '@ant-design/icons';
import { useI18n, type Translate } from '../i18n';
import { docExample, docOpText, docString, docTag } from './apiDocsI18n';
import { REQUEST_TIMEOUT_MS, adminPathHeader, langHeader, withTimeout } from '../api';

// API Docs — 88Task client panel ke Swagger wale andaaz me:
// upar title aur Authorize, phir vishay (tag) ke hisaab se
// endpoint ki suchi; har endpoint kholne par parameter, request
// body ka udaharan, Try it out se asal call, curl aur jawab.
// Page server ki OpenAPI spec (/api/v1/openapi.json) padhkar
// banta hai — docs aur asal API kabhi alag nahi hote. Spec me
// sirf customer raaste hain.

type Param = {
  name: string;
  in: string;
  required?: boolean;
  description?: string;
  schema?: { type?: string };
};
type Operation = {
  tags?: string[];
  summary?: string;
  description?: string;
  parameters?: Param[];
  requestBody?: {
    content?: Record<string, { example?: unknown }>;
  };
  responses?: Record<
    string,
    { description?: string; content?: Record<string, { example?: unknown }> }
  >;
  security?: unknown[];
};
type Spec = {
  info: { title: string; version: string; description?: string };
  tags?: { name: string; description?: string }[];
  paths: Record<string, Record<string, Operation>>;
};

const METHOD_COLOR: Record<string, string> = {
  get: '#0e7c86',
  post: '#0a6670',
  put: '#8a5a12',
  patch: '#8a5a12',
  delete: '#b3372c',
};
const KEY_STORAGE = 'wapix_docs_key';

// Chhota markdown: **bold**, `code`, nayi line, 1. wali suchi.
function renderText(text: string) {
  return text.split('\n').map((line, i) => {
    const parts = line.split(/(\*\*[^*]+\*\*|`[^`]+`)/g).map((part, j) => {
      if (part.startsWith('**') && part.endsWith('**'))
        return <strong key={j}>{part.slice(2, -2)}</strong>;
      if (part.startsWith('`') && part.endsWith('`'))
        return (
          <code key={j} className="wx-doc-inline-code">
            {part.slice(1, -1)}
          </code>
        );
      return <span key={j}>{part}</span>;
    });
    if (!line.trim()) return <div key={i} style={{ height: 8 }} />;
    return (
      <div key={i} style={{ lineHeight: 1.65 }}>
        {parts}
      </div>
    );
  });
}

function CodeBox({ text, label, t }: { text: string; label?: string; t: Translate }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="wx-doc-code-wrap">
      <div className="wx-doc-code-head">
        <span>{label ?? ''}</span>
        <Button
          size="small"
          type="text"
          icon={copied ? <CheckOutlined /> : <CopyOutlined />}
          onClick={async () => {
            try {
              await navigator.clipboard.writeText(text);
              setCopied(true);
              window.setTimeout(() => setCopied(false), 1600);
            } catch {
              message.error(t('docs.copyFailed'));
            }
          }}
        >
          {copied ? t('docs.copied') : t('docs.copy')}
        </Button>
      </div>
      <pre className="wx-doc-code">{text}</pre>
    </div>
  );
}

function OperationRow({
  method,
  path,
  op: rawOp,
  apiKey,
}: {
  method: string;
  path: string;
  op: Operation;
  apiKey: string;
}) {
  const { lang, t } = useI18n();
  const text = docOpText(lang, method, path, {
    summary: rawOp.summary ?? '',
    description: rawOp.description,
  });
  const op = { ...rawOp, summary: text.summary, description: text.description };
  const [open, setOpen] = useState(false);
  const [trying, setTrying] = useState(false);
  const [values, setValues] = useState<Record<string, string>>({});
  const rawExample = op.requestBody?.content?.['application/json']?.example;
  const example = rawExample !== undefined ? docExample(lang, rawExample) : undefined;
  const [body, setBody] = useState(
    example !== undefined ? JSON.stringify(example, null, 2) : '',
  );
  // Bhasha badle aur body haath se na badli ho to udaharan bhi
  // nayi bhasha me ho jaye.
  const [lastExampleText, setLastExampleText] = useState(body);
  useEffect(() => {
    const text = example !== undefined ? JSON.stringify(example, null, 2) : '';
    if (text !== lastExampleText) {
      if (body === lastExampleText) setBody(text);
      setLastExampleText(text);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lang]);
  const [result, setResult] = useState<{ status: number; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const color = METHOD_COLOR[method] ?? '#5c6f76';
  const needsAuth = op.security === undefined;

  const buildUrl = () => {
    let url = '/api/v1' + path;
    const query: string[] = [];
    for (const p of op.parameters ?? []) {
      const v = (values[p.name] ?? '').trim();
      if (p.in === 'path') url = url.replace(`{${p.name}}`, encodeURIComponent(v || `{${p.name}}`));
      else if (p.in === 'query' && v) query.push(`${p.name}=${encodeURIComponent(v)}`);
    }
    return query.length ? `${url}?${query.join('&')}` : url;
  };

  const curl = () => {
    const lines = [`curl -X ${method.toUpperCase()} '${window.location.origin}${buildUrl()}'`];
    if (needsAuth) lines.push(`  -H 'Authorization: Bearer ${apiKey || '<api-key>'}'`);
    if (example !== undefined) {
      lines.push(`  -H 'Content-Type: application/json'`);
      lines.push(`  -d '${body.replace(/\s*\n\s*/g, ' ')}'`);
    }
    return lines.join(' \\\n');
  };

  const execute = async () => {
    setBusy(true);
    setResult(null);
    try {
      // Gupt admin page se docs khule hon aur Authorize me admin
      // key lagi ho to saboot header bhi jayega, warna server
      // admin key mana kar dega. Aam page par ye khaali rehta hai.
      const headers: Record<string, string> = { ...langHeader(), ...adminPathHeader() };
      if (needsAuth && apiKey) headers.Authorization = `Bearer ${apiKey}`;
      let payload: string | undefined;
      if (example !== undefined && method !== 'get') {
        headers['Content-Type'] = 'application/json';
        payload = body;
      }
      // Aam request wali samay-seema — atki call par timeout ka
      // sandesh chuni bhasha me dikhega, page ghumta nahi rahega.
      const result = await withTimeout(REQUEST_TIMEOUT_MS, async (signal) => {
        const res = await fetch(buildUrl(), {
          method: method.toUpperCase(),
          headers,
          body: payload,
          signal,
        });
        return { status: res.status, text: await res.text() };
      });
      let pretty = result.text;
      try {
        pretty = JSON.stringify(JSON.parse(result.text), null, 2);
      } catch {
        /* jaisa aaya waisa */
      }
      setResult({ status: result.status, text: pretty });
    } catch (e) {
      setResult({ status: 0, text: e instanceof Error ? e.message : t('docs.networkError') });
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="wx-doc-op">
      <button
        type="button"
        className="wx-doc-op-head"
        onClick={() => setOpen(!open)}
      >
        <span className="wx-doc-method" style={{ background: color }}>
          {method.toUpperCase()}
        </span>
        <span className="wx-doc-path">{path}</span>
        <span className="wx-doc-summary">{op.summary}</span>
        <span className="wx-doc-op-icons">
          {needsAuth && <LockOutlined style={{ color: '#5c6f76' }} />}
          {open ? <DownOutlined /> : <RightOutlined />}
        </span>
      </button>
      {open && (
        <div className="wx-doc-op-body">
          {op.description && <div style={{ marginBottom: 14 }}>{renderText(op.description)}</div>}

          {(op.parameters?.length ?? 0) > 0 && (
            <>
              <div className="wx-doc-h">{t('docs.parameters')}</div>
              <div className="wx-doc-params">
                {op.parameters!.map((p) => (
                  <div key={p.name} className="wx-doc-param">
                    <div>
                      <code className="wx-doc-inline-code">{p.name}</code>{' '}
                      <span style={{ color: '#5c6f76', fontSize: 12 }}>
                        {p.in}
                        {p.required ? ` · ${t('docs.required')}` : ''}
                      </span>
                      {p.description && (
                        <div style={{ color: '#5c6f76', fontSize: 13, marginTop: 2 }}>
                          {docString(lang, p.description)}
                        </div>
                      )}
                    </div>
                    <Input
                      placeholder={p.name}
                      disabled={!trying}
                      value={values[p.name] ?? ''}
                      onChange={(e) => setValues({ ...values, [p.name]: e.target.value })}
                      style={{ maxWidth: 320 }}
                    />
                  </div>
                ))}
              </div>
            </>
          )}

          {example !== undefined && (
            <>
              <div className="wx-doc-h">{t('docs.requestBody')}</div>
              {trying ? (
                <Input.TextArea
                  value={body}
                  onChange={(e) => setBody(e.target.value)}
                  autoSize={{ minRows: 4, maxRows: 14 }}
                  style={{ fontFamily: 'ui-monospace, Menlo, Consolas, monospace', fontSize: 13 }}
                />
              ) : (
                <CodeBox text={JSON.stringify(example, null, 2)} label="application/json" t={t} />
              )}
            </>
          )}

          <Space wrap style={{ margin: '14px 0' }}>
            {!trying ? (
              <Button onClick={() => setTrying(true)}>{t('docs.tryItOut')}</Button>
            ) : (
              <>
                <Button type="primary" loading={busy} onClick={execute}>
                  {t('docs.execute')}
                </Button>
                <Button
                  onClick={() => {
                    setTrying(false);
                    setResult(null);
                  }}
                >
                  {t('common.cancel')}
                </Button>
              </>
            )}
          </Space>

          {trying && <CodeBox text={curl()} label="curl" t={t} />}

          {result && (
            <>
              <div className="wx-doc-h">
                {t('docs.response')}{' '}
                <span
                  style={{
                    color: result.status >= 200 && result.status < 300 ? '#1a7f4b' : '#b3372c',
                    fontWeight: 700,
                  }}
                >
                  {result.status || t('docs.networkError')}
                </span>
              </div>
              <CodeBox text={result.text} label={t('docs.responseBody')} t={t} />
            </>
          )}

          <div className="wx-doc-h">{t('docs.responses')}</div>
          {Object.entries(op.responses ?? {}).map(([code, r]) => {
            const rawEx = r.content?.['application/json']?.example;
            const ex = rawEx !== undefined ? docExample(lang, rawEx) : undefined;
            return (
              <div key={code} style={{ marginBottom: 10 }}>
                <Space size={8}>
                  <span
                    style={{
                      color: code.startsWith('2') ? '#1a7f4b' : code.startsWith('4') ? '#8a5a12' : '#b3372c',
                      fontWeight: 700,
                    }}
                  >
                    {code}
                  </span>
                  <span>{docString(lang, r.description)}</span>
                </Space>
                {ex !== undefined && (
                  <div style={{ marginTop: 6 }}>
                    <CodeBox text={JSON.stringify(ex, null, 2)} label={t('docs.example')} t={t} />
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

// Special Features hissa — server ki spec me /batches raaste aa
// jayein to wahi se banta hai (apiDocsI18n me unka anuvaad hai);
// tab tak ye sthir hissa teenon bhasha me dikhta hai, taaki docs
// me ye suvidha kabhi gayab na rahe.
function SpecialFeaturesDocsSection() {
  const { t } = useI18n();
  const endpoints: { method: string; path: string; label: Parameters<Translate>[0] }[] = [
    { method: 'post', path: '/batches', label: 'docs.sf.create' },
    { method: 'get', path: '/batches', label: 'docs.sf.list' },
    { method: 'get', path: '/batches/{id}', label: 'docs.sf.get' },
    { method: 'post', path: '/batches/{id}/pause', label: 'docs.sf.pause' },
    { method: 'post', path: '/batches/{id}/resume', label: 'docs.sf.resume' },
    { method: 'post', path: '/batches/{id}/cancel', label: 'docs.sf.cancel' },
    { method: 'post', path: '/batches/estimate', label: 'docs.sf.estimate' },
    { method: 'post', path: '/batches/test', label: 'docs.sf.test' },
    { method: 'post', path: '/batches/{id}/copy', label: 'docs.sf.copy' },
    { method: 'patch', path: '/batches/{id}', label: 'docs.sf.update' },
    { method: 'get', path: '/batches/{id}/report.csv', label: 'docs.sf.reportCsv' },
    { method: 'get', path: '/batches/{id}/clicks', label: 'docs.sf.clicks' },
    { method: 'post', path: '/batches/{id}/approve', label: 'docs.sf.approve' },
    { method: 'get', path: '/batches/{id}/audit', label: 'docs.sf.audit' },
    { method: 'get', path: '/batch-presets', label: 'docs.sf.presetsList' },
    { method: 'post', path: '/batch-presets', label: 'docs.sf.presetsSave' },
    { method: 'delete', path: '/batch-presets/{id}', label: 'docs.sf.presetsDelete' },
    { method: 'get', path: '/optouts', label: 'docs.sf.optoutsList' },
    { method: 'post', path: '/optouts', label: 'docs.sf.optoutsAdd' },
    { method: 'delete', path: '/optouts', label: 'docs.sf.optoutsDelete' },
  ];
  const example = JSON.stringify(
    {
      instance_id: '<instance-id>',
      name: t('docs.sf.exampleName'),
      recipients: [
        { phone: '919845221109', name: 'Nisha', vars: { city: 'Pune' } },
        { phone: '919702334581', name: 'Kabir', vars: { city: 'Indore' } },
      ],
      messages: [t('docs.sf.exampleMessage')],
      settings: {
        preset: 'normal',
        typing_seconds: 3,
        delay_min_seconds: 10,
        delay_max_seconds: 25,
        batch_size: 20,
        rest_seconds: 120,
        check_numbers: true,
        dedupe: true,
        scheduled_at: '2026-12-20T10:00:00+05:30',
        quiet_hours: {
          enabled: true,
          start_hour: 22,
          end_hour: 8,
          timezone: 'Asia/Kolkata',
        },
        hourly_limit: 100,
        daily_limit: 500,
      },
    },
    null,
    2,
  );
  return (
    <section style={{ marginTop: 26 }}>
      <div className="wx-doc-tag">
        {t('docs.sf.title')}
        <span>{t('docs.sf.desc')}</span>
      </div>
      {endpoints.map(({ method, path, label }) => {
        const color = METHOD_COLOR[method] ?? '#5c6f76';
        return (
          <div key={method + path} className="wx-doc-op" style={{ borderColor: color }}>
            <div
              className="wx-doc-op-head"
              style={{ background: `${color}14`, cursor: 'default' }}
            >
              <span className="wx-doc-method" style={{ background: color }}>
                {method.toUpperCase()}
              </span>
              <span className="wx-doc-path">{path}</span>
              <span className="wx-doc-summary">{t(label)}</span>
              <span className="wx-doc-op-icons">
                <LockOutlined style={{ color: '#5c6f76' }} />
              </span>
            </div>
          </div>
        );
      })}
      <div className="wx-doc-h" style={{ marginTop: 14 }}>
        POST /batches — {t('docs.requestBody')}
      </div>
      <CodeBox text={example} label="application/json" t={t} />
      <div style={{ lineHeight: 1.65, marginTop: 10 }}>{t('docs.sf.notes')}</div>
      <div style={{ lineHeight: 1.65, marginTop: 10 }}>{t('docs.sf.moreNotes')}</div>
    </section>
  );
}

export default function ApiDocsPage({ initialKey = '' }: { initialKey?: string }) {
  const { lang, t } = useI18n();
  const [spec, setSpec] = useState<Spec | null>(null);
  const [error, setError] = useState('');
  const [apiKey, setApiKey] = useState(() => {
    try {
      return initialKey || localStorage.getItem(KEY_STORAGE) || '';
    } catch {
      return initialKey;
    }
  });
  const [keyDraft, setKeyDraft] = useState(apiKey);

  useEffect(() => {
    withTimeout(REQUEST_TIMEOUT_MS, async (signal) => {
      const r = await fetch('/api/v1/openapi.json', {
        headers: { ...langHeader() },
        signal,
      });
      if (!r.ok) throw new Error(`HTTP ${r.status}`);
      return r.json() as Promise<Spec>;
    })
      .then(setSpec)
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
  }, []);

  const groups = useMemo(() => {
    if (!spec) return [];
    const byTag = new Map<string, { method: string; path: string; op: Operation }[]>();
    for (const [path, methods] of Object.entries(spec.paths)) {
      for (const [method, op] of Object.entries(methods)) {
        const tag = op.tags?.[0] ?? 'API';
        if (!byTag.has(tag)) byTag.set(tag, []);
        byTag.get(tag)!.push({ method, path, op });
      }
    }
    const order = (spec.tags ?? []).map((t) => t.name);
    return [...byTag.entries()].sort(
      (a, b) => order.indexOf(a[0]) - order.indexOf(b[0]),
    );
  }, [spec]);

  if (error)
    return (
      <Space wrap size={12}>
        <span style={{ fontWeight: 600, textDecoration: 'underline', color: '#b3372c' }}>
          {t('docs.loadFailed', { error })}
        </span>
        <Button size="small" onClick={() => window.location.reload()}>
          {t('common.retry')}
        </Button>
      </Space>
    );
  if (!spec)
    return (
      <div style={{ textAlign: 'center', padding: 48 }}>
        <Spin size="large" tip={t('docs.loading')} />
      </div>
    );

  return (
    <div className="wx-docs">
      <div className="wx-doc-info">
        <Space size={10} wrap>
          <span style={{ fontSize: 26, fontWeight: 750, color: '#0b2a30' }}>{spec.info.title}</span>
          <span style={{ color: '#5c6f76', fontSize: 13 }}>
            v{spec.info.version} · OpenAPI 3.0
          </span>
        </Space>
        <p style={{ margin: '10px 0 0', color: '#42565e', fontSize: 14, maxWidth: 760 }}>
          {t('docs.intro')}
        </p>
      </div>

      <div className="wx-doc-auth">
        <Space wrap size={10}>
          <strong>{t('docs.authorize')}</strong>
          <Input.Password
            placeholder={t('docs.keyPlaceholder')}
            value={keyDraft}
            onChange={(e) => setKeyDraft(e.target.value)}
            style={{ width: 340, maxWidth: '80vw' }}
          />
          <Button
            type="primary"
            onClick={() => {
              setApiKey(keyDraft.trim());
              try {
                localStorage.setItem(KEY_STORAGE, keyDraft.trim());
              } catch {
                /* localStorage band ho to sirf is page ke liye */
              }
              message.success(keyDraft.trim() ? t('docs.keySaved') : t('docs.keyRemoved'));
            }}
          >
            {t('docs.authorize')}
          </Button>
          {apiKey && <span style={{ color: '#1a7f4b', fontWeight: 600 }}>● {t('docs.keySet')}</span>}
        </Space>
        <div style={{ fontSize: 12.5, color: '#5c6f76', marginTop: 6 }}>
          {t('docs.keyHint')}
        </div>
      </div>

      {!Object.keys(spec.paths).some((path) => path.startsWith('/batches')) && (
        <SpecialFeaturesDocsSection />
      )}

      {groups.map(([tag, ops]) => {
        const tagText = docTag(lang, tag, spec.tags?.find((x) => x.name === tag)?.description);
        return (
        <section key={tag} style={{ marginTop: 26 }}>
          <div className="wx-doc-tag">
            {tagText.name}
            <span>{tagText.description}</span>
          </div>
          {ops.map(({ method, path, op }) => (
            <OperationRow key={method + path} method={method} path={path} op={op} apiKey={apiKey} />
          ))}
        </section>
        );
      })}
    </div>
  );
}
