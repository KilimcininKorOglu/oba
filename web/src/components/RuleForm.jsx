import { useState } from 'react';
import { CheckField, FormActions, SelectField, TextField } from './controls';

const emptyRule = { target: '', subject: '', scope: 'subtree', rights: [], attributes: [], deny: false };

const allRights = ['read', 'write', 'add', 'delete', 'search', 'compare', 'all', 'proxy'];

/**
 * Adds an ACL rule, or edits `rule`. `onSave(rule)` returns whether the server took
 * it. The form does not show the attributes of a rule, but it keeps them.
 */
export default function RuleForm({ rule, onCancel, onSave }) {
  const [form, setForm] = useState({ ...emptyRule, ...rule });
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setSaving(true);
    const saved = await onSave({ ...form, attributes: form.attributes.length > 0 ? form.attributes : undefined });
    if (!saved) setSaving(false);
  };

  const toggleRight = (right) => setForm({
    ...form,
    rights: form.rights.includes(right) ? form.rights.filter(r => r !== right) : [...form.rights, right]
  });

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      <TextField
        label="Target (DN or *)"
        required
        autoFocus
        className="font-mono"
        placeholder="ou=users,dc=example,dc=com"
        value={form.target}
        onChange={(e) => setForm({ ...form, target: e.target.value })}
      />
      <TextField
        label="Subject (authenticated, anonymous, self or DN)"
        required
        className="font-mono"
        placeholder="authenticated"
        value={form.subject}
        onChange={(e) => setForm({ ...form, subject: e.target.value })}
      />
      <SelectField label="Scope" value={form.scope} onChange={(e) => setForm({ ...form, scope: e.target.value })}>
        <option value="base">Only the target</option>
        <option value="one">One level below</option>
        <option value="subtree">Target and all levels below</option>
      </SelectField>
      <fieldset>
        <legend className="mb-1 font-medium">Rights</legend>
        <div className="grid grid-cols-2">
          {allRights.map(right => (
            <CheckField key={right} label={right} checked={form.rights.includes(right)} onChange={() => toggleRight(right)} />
          ))}
        </div>
      </fieldset>
      <CheckField
        label="Deny these rights instead of allowing them"
        checked={form.deny}
        onChange={(e) => setForm({ ...form, deny: e.target.checked })}
      />
      <FormActions
        saving={saving}
        saveLabel={rule ? 'Save rule' : 'Create rule'}
        savingLabel={rule ? 'Saving...' : 'Creating...'}
        onCancel={onCancel}
      />
    </form>
  );
}
