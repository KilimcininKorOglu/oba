import { useState } from 'react';
import api from '../api/client';
import EntrySelect from './EntrySelect';
import { FormActions, TextField } from './controls';
import { useToast } from '../context/ToastContext';
import { firstValueChanges } from '../utils/changes';
import { entryName, escapeDNValue } from '../utils/dn';
import { attributeValues } from '../utils/filter';

const emptyForm = { uid: '', givenName: '', sn: '', mail: '', password: '', groups: [] };

function formOf(user, groups) {
  const firstValue = (name) => attributeValues(user, name)[0] || '';
  return {
    uid: firstValue('uid') || entryName(user.dn),
    givenName: firstValue('givenName'),
    sn: firstValue('sn'),
    mail: firstValue('mail'),
    password: '',
    groups: groups.map(group => group.dn)
  };
}

function userChanges(user, form, fullName) {
  const change = (name, value) => firstValueChanges(name, attributeValues(user, name), value);
  const nameChanges = [...change('givenName', form.givenName), ...change('sn', form.sn)];
  return [
    ...nameChanges,
    // A full name that somebody wrote by hand stays until the name changes.
    ...(nameChanges.length > 0 ? change('cn', fullName) : []),
    ...change('mail', form.mail)
  ];
}

/** Writes the user without the groups and returns the DN. */
async function saveUser(user, form, baseDN) {
  const fullName = [form.givenName, form.sn].filter(Boolean).join(' ');
  if (user) {
    const changes = userChanges(user, form, fullName);
    if (changes.length > 0) await api.modifyEntry(user.dn, changes);
    return user.dn;
  }
  const dn = `uid=${escapeDNValue(form.uid)},ou=users,${baseDN}`;
  await api.addEntry(dn, {
    objectClass: ['inetOrgPerson', 'organizationalPerson', 'person', 'top'],
    uid: [form.uid],
    sn: [form.sn],
    cn: [fullName],
    ...(form.givenName && { givenName: [form.givenName] }),
    ...(form.mail && { mail: [form.mail] }),
    ...(form.password && { userPassword: [form.password] })
  });
  return dn;
}

/** Adds a user, or edits `user`, who is now in `groups`. */
export default function UserForm({ user, groups, groupClass, baseDN, onCancel, onSaved }) {
  const { showToast } = useToast();
  const [form, setForm] = useState(() => (user ? formOf(user, groups) : emptyForm));
  const [saving, setSaving] = useState(false);

  const field = (name) => ({
    value: form[name],
    onChange: (e) => setForm({ ...form, [name]: e.target.value })
  });

  const handleSubmit = async (e) => {
    e.preventDefault();
    const leftGroups = groups.filter(({ dn }) => !form.groups.includes(dn));
    const joinedGroups = form.groups.filter(dn => !groups.some(group => group.dn === dn));
    const emptied = leftGroups.find(group => group.onlyMember);
    if (emptied) {
      showToast(`The group ${entryName(emptied.dn)} has no other member. Add one to it first.`, 'error');
      return;
    }

    setSaving(true);
    try {
      const userDN = await saveUser(user, form, baseDN);
      for (const { dn } of leftGroups) {
        await api.modifyEntry(dn, [{ operation: 'delete', attribute: 'member', values: [userDN] }]);
      }
      for (const dn of joinedGroups) {
        await api.modifyEntry(dn, [{ operation: 'add', attribute: 'member', values: [userDN] }]);
      }
      showToast(user ? 'User updated' : 'User created', 'success');
      onSaved();
    } catch (err) {
      showToast(err.message, 'error');
      setSaving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      {!user && <TextField label="User ID" required autoFocus {...field('uid')} />}
      <TextField label="First name" optional {...field('givenName')} />
      <TextField label="Surname" required {...field('sn')} />
      <TextField label="Email" optional type="email" {...field('mail')} />
      {!user && (
        <TextField label="Password" optional type="password" autoComplete="new-password" {...field('password')} />
      )}
      <EntrySelect
        label="Groups"
        base={`ou=groups,${baseDN}`}
        objectClass={groupClass}
        value={form.groups}
        onChange={(selected) => setForm({ ...form, groups: selected })}
        placeholder="Select groups"
      />
      <FormActions
        saving={saving}
        saveLabel={user ? 'Save user' : 'Create user'}
        savingLabel={user ? 'Saving...' : 'Creating...'}
        onCancel={onCancel}
      />
    </form>
  );
}
