import { useState } from 'react';
import { Plus, Trash2, Pencil, UserX, UserCheck, Unlock, MoveRight } from 'lucide-react';
import api from '../api/client';
import Header from '../components/Header';
import Modal from '../components/Modal';
import EntrySelect from '../components/EntrySelect';
import MoveEntryModal from '../components/MoveEntryModal';
import Pagination from '../components/Pagination';
import SearchBox from '../components/SearchBox';
import { useToast } from '../context/ToastContext';
import { useDirectoryPage } from '../hooks/useDirectoryPage';
import { firstValueChanges } from '../utils/changes';
import { dnKey, entryName, escapeDNValue } from '../utils/dn';
import { anyValueFilter, attributeValues } from '../utils/filter';

const emptyForm = { uid: '', givenName: '', sn: '', mail: '', password: '', groups: [] };
const searchAttributes = ['uid', 'cn', 'mail'];
const usersPerFilter = 10; // The DNs of a whole page do not fit in one URL.

// The page changes `member`, which only this class allows.
const groupClass = 'groupOfNames';

/** Returns the groups of each user under the key of the user's DN. */
async function loadGroups(users, baseDN) {
  const parts = [];
  for (let i = 0; i < users.length; i += usersPerFilter) {
    parts.push(users.slice(i, i + usersPerFilter).map(user => user.dn));
  }
  const answers = await Promise.all(parts.map(dns => api.searchEntries({
    baseDN: `ou=groups,${baseDN}`,
    scope: 'sub',
    filter: anyValueFilter(groupClass, 'member', dns),
    attributes: 'member'
  })));

  const groups = new Map(users.map(user => [dnKey(user.dn), new Map()]));
  for (const group of answers.flatMap(answer => answer.entries)) {
    const members = attributeValues(group, 'member');
    for (const member of members) {
      groups.get(dnKey(member))?.set(group.dn, { dn: group.dn, onlyMember: members.length === 1 });
    }
  }
  return groups;
}

async function loadLocks(users) {
  if (users.length === 0) return new Set();
  const { accounts } = await api.getLockStatuses(users.map(user => user.dn));
  return new Set(accounts.filter(account => account.locked).map(account => account.dn));
}

async function loadDetails(users, baseDN) {
  const [groups, locked] = await Promise.all([loadGroups(users, baseDN), loadLocks(users)]);
  return { groups, locked };
}

const isUserDisabled = (user) =>
  ['true', '1', 'yes'].includes(attributeValues(user, 'obaDisabled')[0]?.toLowerCase());

export default function Users() {
  const { showToast } = useToast();
  const { baseDN, entries: users, details, loading, empty, query, pagination, reload, search, goTo } =
    useDirectoryPage({ ou: 'users', objectClass: 'person', searchAttributes, loadDetails });
  const [showModal, setShowModal] = useState(false);
  const [moveUser, setMoveUser] = useState(null);
  const [editUser, setEditUser] = useState(null);
  const [formLoading, setFormLoading] = useState(false);
  const [form, setForm] = useState(emptyForm);

  const getUserGroups = (user) => [...(details?.groups.get(dnKey(user.dn))?.values() ?? [])];

  // run reports the result of a change and shows the page again.
  const run = async (change, message) => {
    try {
      await change();
      showToast(message, 'success');
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleDelete = (dn) => {
    if (!confirm(`Delete user ${dn}?`)) return;
    run(() => api.deleteEntry(dn), 'User deleted');
  };

  const handleToggleStatus = (user) => (
    isUserDisabled(user)
      ? run(() => api.enableEntry(user.dn), 'User enabled')
      : run(() => api.disableEntry(user.dn), 'User disabled')
  );

  const openAddModal = () => {
    setEditUser(null);
    setForm(emptyForm);
    setShowModal(true);
  };

  const openEditModal = (user) => {
    const firstValue = (name) => attributeValues(user, name)[0] || '';
    setEditUser(user);
    setForm({
      uid: firstValue('uid') || entryName(user.dn),
      givenName: firstValue('givenName'),
      sn: firstValue('sn'),
      mail: firstValue('mail'),
      password: '',
      groups: getUserGroups(user).map(group => group.dn)
    });
    setShowModal(true);
  };

  const userChanges = (fullName) => {
    const change = (name, value) => firstValueChanges(name, attributeValues(editUser, name), value);
    const nameChanges = [...change('givenName', form.givenName), ...change('sn', form.sn)];
    return [
      ...nameChanges,
      // A full name that somebody wrote by hand stays until the name changes.
      ...(nameChanges.length > 0 ? change('cn', fullName) : []),
      ...change('mail', form.mail),
      ...(form.password ? [{ operation: 'replace', attribute: 'userPassword', values: [form.password] }] : [])
    ];
  };

  // saveUser writes the user without the groups and returns the DN.
  const saveUser = async () => {
    const fullName = [form.givenName, form.sn].filter(Boolean).join(' ');
    if (editUser) {
      const changes = userChanges(fullName);
      if (changes.length > 0) await api.modifyEntry(editUser.dn, changes);
      return editUser.dn;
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
  };

  const handleSubmit = async (e) => {
    e.preventDefault();
    const currentGroups = editUser ? getUserGroups(editUser) : [];
    const leftGroups = currentGroups.filter(({ dn }) => !form.groups.includes(dn));
    const joinedGroups = form.groups.filter(dn => !currentGroups.some(group => group.dn === dn));
    const emptied = leftGroups.find(group => group.onlyMember);
    if (emptied) {
      showToast(`The group ${entryName(emptied.dn)} has no other member. Add one to it first.`, 'error');
      return;
    }

    setFormLoading(true);
    try {
      const userDN = await saveUser();
      for (const { dn } of leftGroups) {
        await api.modifyEntry(dn, [{ operation: 'delete', attribute: 'member', values: [userDN] }]);
      }
      for (const dn of joinedGroups) {
        await api.modifyEntry(dn, [{ operation: 'add', attribute: 'member', values: [userDN] }]);
      }
      showToast(editUser ? 'User updated' : 'User created', 'success');
      setShowModal(false);
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setFormLoading(false);
    }
  };

  return (
    <div>
      <Header
        title="Users"
        actions={
          <button
            onClick={openAddModal}
            className="flex items-center gap-2 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-lg"
          >
            <Plus className="w-4 h-4" />
            Add User
          </button>
        }
      />

      <SearchBox value={query} onSearch={search} placeholder="Search by name, user ID or email" />

      {empty ? (
        <div className="text-center py-8 text-zinc-500">{loading ? 'Loading...' : 'No users found'}</div>
      ) : (
        <div className={`bg-zinc-800 border border-zinc-700 rounded-lg overflow-hidden ${loading ? 'opacity-60' : ''}`}>
          <div className="overflow-x-auto">
            <table className="min-w-full divide-y divide-zinc-700">
              <thead className="bg-zinc-900">
                <tr>
                  <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">Name</th>
                  <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">Email</th>
                  <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">Status</th>
                  <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">Groups</th>
                  <th className="px-6 py-3 text-right text-xs font-medium text-zinc-400 uppercase">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-700">
                {users.map((user) => (
                  <UserRow
                    key={user.dn}
                    user={user}
                    groups={getUserGroups(user)}
                    locked={details.locked.has(user.dn)}
                    onUnlock={() => run(() => api.unlockEntry(user.dn), 'Account unlocked')}
                    onToggleStatus={() => handleToggleStatus(user)}
                    onMove={() => setMoveUser(user)}
                    onEdit={() => openEditModal(user)}
                    onDelete={() => handleDelete(user.dn)}
                  />
                ))}
              </tbody>
            </table>
          </div>
          <Pagination pagination={pagination} count={users.length} onPageChange={goTo} />
        </div>
      )}

      <Modal isOpen={showModal} onClose={() => setShowModal(false)} title={editUser ? 'Edit User' : 'Add User'}>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">User ID (uid) *</label>
            <input
              type="text"
              required
              value={form.uid}
              onChange={(e) => setForm({ ...form, uid: e.target.value })}
              disabled={!!editUser}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500 disabled:opacity-50 disabled:cursor-not-allowed"
              placeholder="jdoe"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">First Name (givenName)</label>
            <input
              type="text"
              value={form.givenName}
              onChange={(e) => setForm({ ...form, givenName: e.target.value })}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
              placeholder="John"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Surname (sn) *</label>
            <input
              type="text"
              required
              value={form.sn}
              onChange={(e) => setForm({ ...form, sn: e.target.value })}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
              placeholder="Doe"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Email</label>
            <input
              type="email"
              value={form.mail}
              onChange={(e) => setForm({ ...form, mail: e.target.value })}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
              placeholder="jdoe@example.com"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">
              {editUser ? 'New Password (leave empty to keep current)' : 'Password'}
            </label>
            <input
              type="password"
              value={form.password}
              onChange={(e) => setForm({ ...form, password: e.target.value })}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Groups</label>
            <EntrySelect
              base={`ou=groups,${baseDN}`}
              objectClass={groupClass}
              value={form.groups}
              onChange={(groups) => setForm({ ...form, groups })}
              placeholder="Select groups..."
            />
          </div>
          {!editUser && (
            <div className="text-sm text-zinc-500">
              DN: <span className="font-mono text-zinc-400">uid={form.uid || '...'},ou=users,{baseDN}</span>
            </div>
          )}
          <div className="flex gap-3 pt-2">
            <button
              type="submit"
              disabled={formLoading}
              className="flex-1 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-md disabled:opacity-50"
            >
              {formLoading ? (editUser ? 'Updating...' : 'Creating...') : (editUser ? 'Update User' : 'Create User')}
            </button>
            <button
              type="button"
              onClick={() => setShowModal(false)}
              className="px-4 py-2 bg-zinc-700 text-zinc-300 rounded-md hover:bg-zinc-600"
            >
              Cancel
            </button>
          </div>
        </form>
      </Modal>

      {moveUser && (
        <MoveEntryModal entry={moveUser} kind="User" base={`ou=users,${baseDN}`} onClose={() => setMoveUser(null)} onMoved={reload} />
      )}
    </div>
  );
}

function UserRow({ user, groups, locked, onUnlock, onToggleStatus, onMove, onEdit, onDelete }) {
  const disabled = isUserDisabled(user);
  return (
    <tr className={`hover:bg-zinc-700/50 ${disabled ? 'opacity-60' : ''}`}>
      <td className="px-6 py-4 whitespace-nowrap">
        <div className="font-medium text-zinc-100">{attributeValues(user, 'cn')[0]}</div>
        <div className="text-sm text-zinc-500">{attributeValues(user, 'uid')[0]}</div>
      </td>
      <td className="px-6 py-4 whitespace-nowrap text-zinc-400">
        {attributeValues(user, 'mail')[0] || '-'}
      </td>
      <td className="px-6 py-4 whitespace-nowrap">
        <div className="flex flex-wrap gap-1">
          {locked && (
            <span className="px-2 py-1 text-xs rounded-full bg-orange-500/20 text-orange-400">
              Locked
            </span>
          )}
          <span className={`px-2 py-1 text-xs rounded-full ${
            disabled ? 'bg-red-500/20 text-red-400' : 'bg-green-500/20 text-green-400'
          }`}>
            {disabled ? 'Disabled' : 'Active'}
          </span>
        </div>
      </td>
      <td className="px-6 py-4">
        {groups.length > 0 ? (
          <div className="flex flex-wrap gap-1">
            {groups.map(({ dn }) => (
              <span key={dn} className="px-2 py-0.5 bg-zinc-700 text-zinc-300 text-xs rounded">
                {entryName(dn)}
              </span>
            ))}
          </div>
        ) : (
          <span className="text-zinc-500">-</span>
        )}
      </td>
      <td className="px-6 py-4 whitespace-nowrap text-right">
        <div className="flex items-center justify-end gap-2">
          {locked && (
            <button onClick={onUnlock} className="text-orange-400 hover:text-orange-300" title="Unlock account">
              <Unlock className="w-4 h-4" />
            </button>
          )}
          <button
            onClick={onToggleStatus}
            className={disabled ? 'text-green-400 hover:text-green-300' : 'text-yellow-400 hover:text-yellow-300'}
            title={disabled ? 'Enable user' : 'Disable user'}
          >
            {disabled ? <UserCheck className="w-4 h-4" /> : <UserX className="w-4 h-4" />}
          </button>
          <button onClick={onMove} className="text-blue-400 hover:text-blue-300" title="Move to another OU">
            <MoveRight className="w-4 h-4" />
          </button>
          <button onClick={onEdit} className="text-zinc-400 hover:text-zinc-200" title="Edit">
            <Pencil className="w-4 h-4" />
          </button>
          <button onClick={onDelete} className="text-red-400 hover:text-red-300" title="Delete">
            <Trash2 className="w-4 h-4" />
          </button>
        </div>
      </td>
    </tr>
  );
}
