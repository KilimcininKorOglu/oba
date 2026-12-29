import { useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { Pencil } from 'lucide-react';
import api from '../api/client';
import EmptyState from '../components/EmptyState';
import Page from '../components/Page';
import { Button, IconButton } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { useChangeToast } from '../hooks/useChangeToast';
import { inputClass } from '../utils/styles';

const loadConfig = () => api.getConfig();

const sections = ['server', 'logging', 'security', 'rest', 'storage'];

const sectionTitles = { server: 'Server', logging: 'Logging', security: 'Security', rest: 'REST', storage: 'Storage' };

// The settings that change without a restart.
const hotReloadableFields = {
  logging: ['level', 'format'],
  server: ['maxConnections', 'readTimeout', 'writeTimeout'],
  'security.rateLimit': ['enabled', 'maxAttempts', 'lockoutDuration'],
  'security.passwordPolicy': ['enabled', 'minLength', 'requireUppercase', 'requireLowercase', 'requireDigit', 'requireSpecial', 'maxAge', 'historyCount'],
  rest: ['rateLimit', 'tokenTTL', 'corsOrigins']
};

const isGroup = (value) => typeof value === 'object' && value !== null && !Array.isArray(value);

/** Returns the typed text as the JSON value it stands for, else as text. */
function parseValue(text) {
  if (text === '') return text;
  try {
    return JSON.parse(text);
  } catch {
    return text; // Not JSON, for example 30s
  }
}

function shownValue(name, value) {
  if (/password|secret|key/i.test(name)) return '********';
  return Array.isArray(value) ? value.join(', ') : String(value);
}

function Setting({ section, name, value, onSave }) {
  const [text, setText] = useState(null); // null while the setting is not edited
  const [saving, setSaving] = useState(false);
  const editable = hotReloadableFields[section]?.includes(name);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setSaving(true);
    await onSave(section, name, parseValue(text));
    setSaving(false);
    setText(null);
  };

  return (
    <div className="grid min-h-14 items-center gap-x-6 border-t border-line py-1.5 @2xl:grid-cols-[15rem_minmax(0,1fr)]">
      <span className="font-medium">{name}</span>
      {text === null ? (
        <div className="flex min-h-10 items-center gap-2">
          <span className="font-mono text-sm break-all">{shownValue(name, value)}</span>
          {editable && (
            <IconButton
              icon={Pencil}
              label={`Edit ${name}`}
              onClick={() => setText(typeof value === 'object' ? JSON.stringify(value) : String(value))}
            />
          )}
        </div>
      ) : (
        <form onSubmit={handleSubmit} className="flex flex-wrap gap-2.5">
          <input
            type="text"
            autoFocus
            aria-label={name}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Escape') setText(null); }}
            className={`${inputClass} max-w-xs font-mono text-sm`}
          />
          <Button type="submit" variant="primary" disabled={saving}>Save</Button>
          <Button onClick={() => setText(null)}>Cancel</Button>
        </form>
      )}
    </div>
  );
}

/** The settings of a section, and after them its groups. `path` is the address of the section. */
function Settings({ path, settings, onSave }) {
  const all = Object.entries(settings);
  return (
    <>
      {all.filter(([, value]) => !isGroup(value)).map(([name, value]) => (
        <Setting key={name} section={path} name={name} value={value} onSave={onSave} />
      ))}
      {all.filter(([, value]) => isGroup(value)).map(([name, value]) => (
        <section key={name} className="mt-8">
          <h2 className="mb-2 text-xl font-bold">{name}</h2>
          <Settings path={`${path}.${name}`} settings={value} onSave={onSave} />
        </section>
      ))}
    </>
  );
}

function SectionLinks({ active }) {
  return (
    <nav aria-label="Sections" className="flex flex-wrap gap-1.5 px-4 pt-1 pb-5">
      {sections.map(section => (
        <Link
          key={section}
          to={`?section=${section}`}
          aria-current={section === active ? 'page' : undefined}
          className={`flex h-11 items-center rounded-lg px-4 font-medium ${section === active ? 'bg-section-tint text-ink' : 'text-muted hover:bg-pane hover:text-ink'}`}
        >
          {sectionTitles[section]}
        </Link>
      ))}
    </nav>
  );
}

export default function Config() {
  const { showToast } = useToast();
  const showChange = useChangeToast();
  const [searchParams] = useSearchParams();
  const { data: config, loading, reload } = useAnswer(loadConfig);

  const asked = searchParams.get('section');
  const section = sections.includes(asked) ? asked : sections[0];

  const handleReload = async () => {
    try {
      await api.reloadConfig();
      showToast('Settings reloaded from the file', 'success');
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleSave = async (path, name, value) => {
    try {
      showChange(`${name} updated`, await api.updateConfigSection(path, { [name]: value }));
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  return (
    <Page title="Config" actions={<Button onClick={handleReload}>Reload from file</Button>}>
      <SectionLinks active={section} />
      {config?.[section] && (
        <div className="max-w-4xl px-4">
          <Settings key={section} path={section} settings={config[section]} onSave={handleSave} />
        </div>
      )}
      {!config?.[section] && !loading && <EmptyState title="No settings to show" />}
    </Page>
  );
}
