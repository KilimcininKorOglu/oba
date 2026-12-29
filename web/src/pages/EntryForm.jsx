import { useState, useCallback } from 'react';
import { useParams, useNavigate } from 'react-router-dom';
import { Plus, X } from 'lucide-react';
import api from '../api/client';
import BinaryValue from '../components/BinaryValue';
import EmptyState from '../components/EmptyState';
import Page from '../components/Page';
import { Button, FormActions, IconButton, TextField } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { useEntryDN } from '../hooks/useEntryDN';
import { isBinary } from '../utils/attributeValue';
import { valueChanges } from '../utils/changes';
import { inputClass } from '../utils/styles';

/**
 * Returns the attributes of the form. Two rows with one name are one attribute, and
 * the case of a name has no meaning.
 */
function formAttributes(rows, loaded) {
  const names = Object.keys(loaded);
  const result = {};
  for (const { key, values } of rows) {
    const filled = values.filter(v => v);
    const typed = key.trim();
    if (!typed || filled.length === 0) continue;
    const known = names.find(name => name.toLowerCase() === typed.toLowerCase());
    if (!known) names.push(typed);
    const name = known ?? typed;
    result[name] = [...(result[name] ?? []), ...filled];
  }
  return result;
}

/**
 * Compares the form with what it showed at the start. So it takes back no change that
 * somebody else made meanwhile. The attributes in `wholeOnly` change only as a whole.
 */
function entryChanges(current, loaded, wholeOnly) {
  const names = new Set([...Object.keys(loaded), ...Object.keys(current)]);
  return [...names].flatMap(attribute => {
    const values = current[attribute] ?? [];
    const changes = valueChanges(attribute, loaded[attribute] ?? [], values);
    const removes = changes.some(change => change.operation === 'delete');
    if (removes && wholeOnly.has(attribute.split(';')[0].toLowerCase())) {
      return [{ operation: 'replace', attribute, values }];
    }
    return changes;
  });
}

const rowsOf = (attributes) => Object.entries(attributes).map(([key, values]) => ({ key, values: [...values] }));

function AttributeRow({ row, onChange, onRemove }) {
  const setValue = (index, value) => onChange({ ...row, values: row.values.map((v, i) => (i === index ? value : v)) });
  return (
    <div className="grid gap-x-4 gap-y-2 border-t border-line py-4 @2xl:grid-cols-[15rem_minmax(0,1fr)]">
      <div className="flex items-start gap-1">
        <IconButton icon={X} label={`Remove attribute ${row.key}`} danger onClick={onRemove} className="mt-0.5" />
        <input
          type="text"
          aria-label="Attribute name"
          placeholder="Attribute name"
          value={row.key}
          onChange={(e) => onChange({ ...row, key: e.target.value })}
          className={`${inputClass} font-semibold`}
        />
      </div>
      <div className="space-y-2">
        {row.values.map((value, i) => (
          <div key={i} className="flex items-center gap-1">
            {isBinary(value) ? (
              <div className="min-w-0 flex-1"><BinaryValue name={row.key} value={value} /></div>
            ) : (
              <input
                type="text"
                aria-label={`Value of ${row.key || 'the attribute'}`}
                placeholder="Value"
                value={value}
                onChange={(e) => setValue(i, e.target.value)}
                className={`${inputClass} font-mono text-sm`}
              />
            )}
            {row.values.length > 1 && (
              <IconButton
                icon={X}
                label="Remove value"
                danger
                onClick={() => onChange({ ...row, values: row.values.filter((_, other) => other !== i) })}
              />
            )}
          </div>
        ))}
        <button
          type="button"
          onClick={() => onChange({ ...row, values: [...row.values, ''] })}
          className="inline-flex h-9 items-center gap-1.5 rounded-md px-2 text-muted hover:bg-section-tint hover:text-ink"
        >
          <Plus className="size-4" aria-hidden="true" />
          Add value
        </button>
      </div>
    </div>
  );
}

/** Edits the entry `dn` with the attributes `loaded`, or without `dn` a new entry. */
function Editor({ dn, loaded, wholeOnly }) {
  const navigate = useNavigate();
  const { showToast } = useToast();
  const [newDN, setNewDN] = useState('');
  const [rows, setRows] = useState(() => (dn ? rowsOf(loaded) : [{ key: 'objectClass', values: [''] }]));
  const [saving, setSaving] = useState(false);

  const save = async () => {
    const attributes = formAttributes(rows, loaded);
    if (!dn) {
      await api.addEntry(newDN, attributes);
      return newDN;
    }
    const changes = entryChanges(attributes, loaded, wholeOnly);
    if (changes.length > 0) await api.modifyEntry(dn, changes);
    return dn;
  };

  const handleSubmit = async (e) => {
    e.preventDefault();
    setSaving(true);
    try {
      const savedDN = await save();
      showToast(dn ? 'Entry updated' : 'Entry created', 'success');
      navigate(`/entries/${encodeURIComponent(savedDN)}`);
    } catch (err) {
      showToast(err.message, 'error');
      setSaving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="max-w-4xl px-4 pt-3">
      <TextField
        label="DN"
        required
        className="font-mono"
        placeholder="cn=name,ou=users,dc=example,dc=com"
        value={dn ?? newDN}
        disabled={dn !== null}
        onChange={(e) => setNewDN(e.target.value)}
      />
      <h2 className="mt-7 mb-3 text-xl font-bold">Attributes</h2>
      {rows.map((row, index) => (
        <AttributeRow
          key={index}
          row={row}
          onChange={(changed) => setRows(rows.map((old, i) => (i === index ? changed : old)))}
          onRemove={() => setRows(rows.filter((_, i) => i !== index))}
        />
      ))}
      <Button onClick={() => setRows([...rows, { key: '', values: [''] }])}>Add attribute</Button>
      <div className="sticky -bottom-8 mt-6 -mb-8 border-t border-line bg-white pt-2 pb-5">
        <FormActions
          saving={saving}
          saveLabel={dn ? 'Save entry' : 'Create entry'}
          savingLabel={dn ? 'Saving...' : 'Creating...'}
          onCancel={() => navigate(-1)}
        />
      </div>
    </form>
  );
}

function EditEntry() {
  const dn = useEntryDN();
  const load = useCallback(() => Promise.all([api.getEntry(dn), api.getAttributesWithoutEquality()]), [dn]);
  const { data, loading } = useAnswer(load);
  if (loading) return <div aria-label="Loading" className="mx-4 mt-10 h-11 max-w-4xl rounded-lg bg-line" />;
  if (!data) return <EmptyState title="Entry not found" />;
  const [entry, wholeOnly] = data;
  return <Editor key={dn} dn={entry.dn} loaded={entry.attributes ?? {}} wholeOnly={wholeOnly} />;
}

export default function EntryForm() {
  const { dn } = useParams();
  return (
    <Page title={dn ? 'Edit entry' : 'Add entry'}>
      {dn ? <EditEntry /> : <Editor dn={null} loaded={{}} />}
    </Page>
  );
}
