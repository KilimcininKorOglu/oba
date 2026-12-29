import { useState } from 'react';
import api from '../api/client';
import EntrySelect from './EntrySelect';
import { CheckField, FormActions, TextField } from './controls';
import { useToast } from '../context/ToastContext';
import { firstValueChanges, valueChanges } from '../utils/changes';
import { departmentCategory, departmentMarks } from '../utils/department';
import { entryName, escapeDNValue } from '../utils/dn';
import { attributeValues } from '../utils/filter';

const emptyForm = { cn: '', description: '', isDepartment: false, members: [] };

const formOf = (group) => ({
  cn: entryName(group.dn),
  description: attributeValues(group, 'description')[0] || '',
  isDepartment: departmentMarks(group).length > 0,
  members: attributeValues(group, 'member')
});

function departmentChanges(group, isDepartment) {
  const marks = departmentMarks(group);
  if (isDepartment === marks.length > 0) return [];
  return [{
    operation: isDepartment ? 'add' : 'delete',
    attribute: 'businessCategory',
    values: isDepartment ? [departmentCategory] : marks
  }];
}

async function saveGroup(group, form, baseDN) {
  // A group cannot be empty (RFC 4519), so the administrator stands in.
  const members = form.members.length > 0 ? form.members : [`cn=admin,${baseDN}`];
  if (group) {
    const changes = [
      ...firstValueChanges('description', attributeValues(group, 'description'), form.description),
      ...departmentChanges(group, form.isDepartment),
      ...valueChanges('member', attributeValues(group, 'member'), members)
    ];
    if (changes.length > 0) await api.modifyEntry(group.dn, changes);
    return;
  }
  await api.addEntry(`cn=${escapeDNValue(form.cn)},ou=groups,${baseDN}`, {
    objectClass: ['groupOfNames', 'top'],
    cn: [form.cn],
    member: members,
    ...(form.description && { description: [form.description] }),
    ...(form.isDepartment && { businessCategory: [departmentCategory] })
  });
}

/** Adds a group, or edits `group`. */
export default function GroupForm({ group, baseDN, onCancel, onSaved }) {
  const { showToast } = useToast();
  const [form, setForm] = useState(() => (group ? formOf(group) : emptyForm));
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setSaving(true);
    try {
      await saveGroup(group, form, baseDN);
      showToast(group ? 'Group updated' : 'Group created', 'success');
      onSaved();
    } catch (err) {
      showToast(err.message, 'error');
      setSaving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      {!group && (
        <TextField label="Name" required autoFocus value={form.cn} onChange={(e) => setForm({ ...form, cn: e.target.value })} />
      )}
      <TextField
        label="Description"
        optional
        value={form.description}
        onChange={(e) => setForm({ ...form, description: e.target.value })}
      />
      <CheckField
        label="This group is a department"
        checked={form.isDepartment}
        onChange={(e) => setForm({ ...form, isDepartment: e.target.checked })}
      />
      <EntrySelect
        label="Members"
        base={`ou=users,${baseDN}`}
        objectClass="person"
        value={form.members}
        onChange={(members) => setForm({ ...form, members })}
        placeholder="Select members"
      />
      <FormActions
        saving={saving}
        saveLabel={group ? 'Save group' : 'Create group'}
        savingLabel={group ? 'Saving...' : 'Creating...'}
        onCancel={onCancel}
      />
    </form>
  );
}
