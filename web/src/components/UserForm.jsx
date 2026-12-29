import { useState } from 'react';
import api from '../api/client';
import EntrySelect from './EntrySelect';
import UserFields, { PhotoField } from './UserFields';
import { FormActions, TextField } from './controls';
import { useToast } from '../context/ToastContext';
import { firstValueChanges } from '../utils/changes';
import { dnKey, entryName, escapeDNValue } from '../utils/dn';
import { attributeValues } from '../utils/filter';
import { hasLinuxAccount, textAttributes } from '../utils/userFields';

const linuxClass = 'posixAccount';

const emptyForm = {
  ...Object.fromEntries(textAttributes.map(name => [name, ''])),
  uid: '',
  jpegPhoto: undefined, // Only a new photo, or null to remove the stored one
  password: '',
  groups: [],
  departmentGroup: null // The DN of the group of the department
};

function formOf(user, groups) {
  const firstValue = (name) => attributeValues(user, name)[0] || '';
  const department = groups.find(group => group.isDepartment);
  return {
    ...emptyForm,
    ...Object.fromEntries(textAttributes.map(name => [name, firstValue(name)])),
    groups: groups.map(group => group.dn),
    // The membership counts. The text can be older than the name of the group.
    ...(department && { departmentNumber: entryName(department.dn), departmentGroup: department.dn })
  };
}

function classChanges(user, form) {
  const stored = attributeValues(user, 'objectClass').filter(name => name.toLowerCase() === linuxClass.toLowerCase());
  const isLinux = hasLinuxAccount(form);
  if (isLinux === stored.length > 0) return [];
  return [isLinux
    ? { operation: 'add', attribute: 'objectClass', values: [linuxClass] }
    : { operation: 'delete', attribute: 'objectClass', values: stored }];
}

function photoChanges(photos, photo) {
  if (photo === undefined) return [];
  // The attribute has no equality rule, so only all values together can change.
  return [{ operation: 'replace', attribute: 'jpegPhoto', values: [...(photo ? [photo] : []), ...photos.slice(1)] }];
}

/** Returns the changes for the fields that differ from `initial`, the form as it opened. */
function userChanges(user, initial, form, fullName, photos) {
  const change = (name, value) => firstValueChanges(name, attributeValues(user, name), value);
  const changed = textAttributes.filter(name => form[name] !== initial[name]);
  const isRenamed = changed.includes('givenName') || changed.includes('sn');
  return [
    ...changed.flatMap(name => change(name, form[name].trim())),
    // A full name that somebody wrote by hand stays until the name changes.
    ...(isRenamed ? change('cn', fullName) : []),
    ...photoChanges(photos, form.jpegPhoto),
    ...classChanges(user, form)
  ];
}

function newAttributes(form, fullName) {
  const attributes = {
    objectClass: ['inetOrgPerson', 'organizationalPerson', 'person', 'top', ...(hasLinuxAccount(form) ? [linuxClass] : [])],
    uid: [form.uid],
    cn: [fullName]
  };
  for (const name of textAttributes) {
    const value = form[name].trim();
    if (value) attributes[name] = [value];
  }
  if (form.jpegPhoto) attributes.jpegPhoto = [form.jpegPhoto];
  if (form.password) attributes.userPassword = [form.password];
  return attributes;
}

/** Writes the user without the groups and returns the DN. */
async function saveUser({ user, initial, form, photos, baseDN }) {
  const fullName = [form.givenName.trim(), form.sn.trim()].filter(Boolean).join(' ');
  if (user) {
    const changes = userChanges(user, initial, form, fullName, photos);
    if (changes.length > 0) await api.modifyEntry(user.dn, changes);
    return user.dn;
  }
  const dn = `uid=${escapeDNValue(form.uid)},ou=users,${baseDN}`;
  await api.addEntry(dn, newAttributes(form, fullName));
  return dn;
}

/** Returns the form with another department. The user leaves the group of the old one. */
function withDepartment(form, text, group = null) {
  const same = (dn, other) => other !== null && dnKey(dn) === dnKey(other);
  const groups = form.groups.filter(dn => !same(dn, form.departmentGroup) && !same(dn, group));
  return { ...form, departmentNumber: text, departmentGroup: group, groups: group ? [...groups, group] : groups };
}

/** Adds a user, or edits `user`, who has the photos and is now in `groups`. */
export default function UserForm({ user, photos = [], groups, groupClass, baseDN, onCancel, onSaved }) {
  const { showToast } = useToast();
  const [initial] = useState(() => (user ? formOf(user, groups) : emptyForm));
  const [form, setForm] = useState(initial);
  const [saving, setSaving] = useState(false);

  const change = (fields) => setForm(shown => ({ ...shown, ...fields }));
  const field = (name) => ({
    value: form[name],
    onChange: (e) => change({ [name]: e.target.value })
  });

  const handleSubmit = async (e) => {
    e.preventDefault();
    const isIn = (dns, dn) => dns.some(other => dnKey(other) === dnKey(dn));
    const leftGroups = groups.filter(({ dn }) => !isIn(form.groups, dn));
    const joinedGroups = form.groups.filter(dn => !isIn(groups.map(group => group.dn), dn));
    const emptied = leftGroups.find(group => group.onlyMember);
    if (emptied) {
      showToast(`The group ${entryName(emptied.dn)} has no other member. Add one to it first.`, 'error');
      return;
    }

    setSaving(true);
    try {
      const userDN = await saveUser({ user, initial, form, photos, baseDN });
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
      <PhotoField
        photo={form.jpegPhoto === undefined ? photos[0] : form.jpegPhoto}
        name={`${form.givenName} ${form.sn}`}
        onChange={(jpegPhoto) => change({ jpegPhoto })}
      />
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
        onChange={(selected) => change({ groups: selected })}
        placeholder="Select groups"
      />
      <UserFields
        form={form}
        baseDN={baseDN}
        onChange={change}
        onDepartment={(text, group) => setForm(shown => withDepartment(shown, text, group))}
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
