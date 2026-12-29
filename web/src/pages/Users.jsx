import { useState, useEffect } from 'react';
import { Link } from 'react-router-dom';
import { Plus, Trash2, Pencil, UserX, UserCheck, Unlock, MoveRight } from 'lucide-react';
import api from '../api/client';
import Header from '../components/Header';
import Modal from '../components/Modal';
import MultiSelect from '../components/MultiSelect';
import { useToast } from '../context/ToastContext';
import { entryName, escapeDNValue, sameDN, splitDN } from '../utils/dn';

export default function Users() {
  const { showToast } = useToast();
  const [users, setUsers] = useState([]);
  const [allGroups, setAllGroups] = useState([]);
  const [total, setTotal] = useState(0); // Also those that the page does not show
  const [allOUs, setAllOUs] = useState([]);
  const [lockedUsers, setLockedUsers] = useState({});
  const [loading, setLoading] = useState(true);
  const [baseDN, setBaseDN] = useState('');
  const [showModal, setShowModal] = useState(false);
  const [showMoveModal, setShowMoveModal] = useState(false);
  const [moveUser, setMoveUser] = useState(null);
  const [moveTarget, setMoveTarget] = useState('');
  const [editUser, setEditUser] = useState(null);
  const [formLoading, setFormLoading] = useState(false);
  const [form, setForm] = useState({ uid: '', givenName: '', sn: '', mail: '', password: '', groups: [] });

  const fetchData = async () => {
    setLoading(true);
    try {
      const config = await api.getConfig();
      const base = config?.directory?.baseDN || 'dc=example,dc=com';
      setBaseDN(base);

      const [usersData, groupsData, ousData] = await Promise.all([
        api.searchEntries({
          baseDN: `ou=users,${base}`,
          scope: 'sub',
          filter: '(objectClass=person)',
          limit: 1000
        }),
        api.searchEntries({
          baseDN: `ou=groups,${base}`,
          scope: 'sub',
          // The page changes `member`, which only this class allows.
          filter: '(objectClass=groupOfNames)',
          limit: 1000
        }),
        api.searchEntries({
          baseDN: base,
          scope: 'sub',
          filter: '(objectClass=organizationalUnit)',
          limit: 1000
        })
      ]);

      setUsers(usersData.entries || []);
      setAllGroups(groupsData.entries || []);
      setTotal(usersData.totalCount || 0);
      setAllOUs(ousData.entries || []);

      // Check lock status for each user
      const lockStatuses = {};
      for (const user of (usersData.entries || [])) {
        try {
          const status = await api.getLockStatus(user.dn);
          if (status.locked) {
            lockStatuses[user.dn] = true;
          }
        } catch {
          // Ignore errors
        }
      }
      setLockedUsers(lockStatuses);
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchData();
  }, []);

  const handleDelete = async (dn) => {
    if (!confirm(`Delete user ${dn}?`)) return;
    try {
      await api.deleteEntry(dn);
      showToast('User deleted', 'success');
      fetchData();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleToggleStatus = async (user) => {
    const isDisabled = isUserDisabled(user);
    try {
      if (isDisabled) {
        await api.enableEntry(user.dn);
        showToast('User enabled', 'success');
      } else {
        await api.disableEntry(user.dn);
        showToast('User disabled', 'success');
      }
      fetchData();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleUnlock = async (user) => {
    try {
      await api.unlockEntry(user.dn);
      setLockedUsers(prev => {
        const next = { ...prev };
        delete next[user.dn];
        return next;
      });
      showToast('Account unlocked', 'success');
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const openMoveModal = (user) => {
    setMoveUser(user);
    setMoveTarget('');
    setShowMoveModal(true);
  };

  const handleMove = async () => {
    if (!moveUser || !moveTarget) return;
    setFormLoading(true);
    try {
      const rdn = splitDN(moveUser.dn)[0];
      await api.moveEntry(moveUser.dn, rdn, moveTarget);
      showToast('User moved successfully', 'success');
      setShowMoveModal(false);
      setMoveUser(null);
      fetchData();
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setFormLoading(false);
    }
  };

  const getAttr = (entry, name) => {
    const attrs = entry.attributes || {};
    const val = attrs[name] || attrs[name.toLowerCase()];
    return Array.isArray(val) ? val : val ? [val] : [];
  };

  const isUserDisabled = (user) => {
    const disabled = getAttr(user, 'obaDisabled')[0] || getAttr(user, 'obadisabled')[0];
    if (!disabled) return false;
    const val = disabled.toLowerCase();
    return val === 'true' || val === '1' || val === 'yes';
  };

  const getUserGroups = (userDN) => {
    return allGroups
      .filter(g => getAttr(g, 'member').some(m => sameDN(m, userDN)))
      .map(g => g.dn);
  };

  const openAddModal = () => {
    setEditUser(null);
    setForm({ uid: '', givenName: '', sn: '', mail: '', password: '', groups: [] });
    setShowModal(true);
  };

  const openEditModal = (user) => {
    const getAttrVal = (name) => {
      const attrs = user.attributes || {};
      // Check lowercase first (server normalizes to lowercase)
      const val = attrs[name.toLowerCase()] || attrs[name];
      return Array.isArray(val) ? val[0] : val || '';
    };
    setEditUser(user);
    setForm({
      uid: getAttrVal('uid') || entryName(user.dn),
      givenName: getAttrVal('givenName'),
      sn: getAttrVal('sn'),
      mail: getAttrVal('mail'),
      password: '',
      groups: getUserGroups(user.dn)
    });
    setShowModal(true);
  };

  const handleSubmit = async (e) => {
    e.preventDefault();
    if (!form.givenName || !form.sn) {
      showToast('First Name and Surname are required', 'error');
      return;
    }

    const fullName = `${form.givenName} ${form.sn}`;
    setFormLoading(true);
    try {
      let userDN;
      
      if (editUser) {
        userDN = editUser.dn;
        const modifications = [];
        modifications.push({ operation: 'replace', attribute: 'givenName', values: [form.givenName] });
        modifications.push({ operation: 'replace', attribute: 'sn', values: [form.sn] });
        modifications.push({ operation: 'replace', attribute: 'cn', values: [fullName] });
        // A replace without values removes the attribute and allows that it is missing.
        modifications.push({ operation: 'replace', attribute: 'mail', values: form.mail ? [form.mail] : [] });
        if (form.password) modifications.push({ operation: 'replace', attribute: 'userPassword', values: [form.password] });

        await api.modifyEntry(editUser.dn, modifications);
      } else {
        if (!form.uid) {
          showToast('UID is required', 'error');
          setFormLoading(false);
          return;
        }
        userDN = `uid=${escapeDNValue(form.uid)},ou=users,${baseDN}`;
        await api.addEntry(userDN, {
          objectClass: ['inetOrgPerson', 'organizationalPerson', 'person', 'top'],
          uid: [form.uid],
          givenName: [form.givenName],
          sn: [form.sn],
          cn: [fullName],
          ...(form.mail && { mail: [form.mail] }),
          ...(form.password && { userPassword: [form.password] })
        });
      }

      const currentGroups = editUser ? getUserGroups(editUser.dn) : [];
      const newGroups = form.groups;

      for (const groupDN of currentGroups) {
        if (!newGroups.includes(groupDN)) {
          const group = allGroups.find(g => g.dn === groupDN);
          if (group) {
            const members = getAttr(group, 'member').filter(m => !sameDN(m, userDN));
            if (members.length > 0) {
              await api.modifyEntry(groupDN, [{ operation: 'replace', attribute: 'member', values: members }]);
            }
          }
        }
      }

      for (const groupDN of newGroups) {
        if (!currentGroups.includes(groupDN)) {
          const group = allGroups.find(g => g.dn === groupDN);
          if (group) {
            const members = [...getAttr(group, 'member'), userDN];
            await api.modifyEntry(groupDN, [{ operation: 'replace', attribute: 'member', values: members }]);
          }
        }
      }

      showToast(editUser ? 'User updated' : 'User created', 'success');
      setShowModal(false);
      setForm({ uid: '', givenName: '', sn: '', mail: '', password: '', groups: [] });
      setEditUser(null);
      fetchData();
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setFormLoading(false);
    }
  };

  const groupOptions = allGroups.map(group => ({
    value: group.dn,
    label: entryName(group.dn)
  }));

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

      {loading ? (
        <div className="text-center py-8 text-zinc-500">Loading...</div>
      ) : users.length === 0 ? (
        <div className="text-center py-8 text-zinc-500">No users found</div>
      ) : (
        <div className="bg-zinc-800 border border-zinc-700 rounded-lg overflow-hidden">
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
              {users.map((user) => {
                const userGroups = getUserGroups(user.dn);
                const disabled = isUserDisabled(user);
                const locked = lockedUsers[user.dn];
                return (
                  <tr key={user.dn} className={`hover:bg-zinc-700/50 ${disabled ? 'opacity-60' : ''}`}>
                    <td className="px-6 py-4 whitespace-nowrap">
                      <div className="font-medium text-zinc-100">{getAttr(user, 'cn')[0]}</div>
                      <div className="text-sm text-zinc-500">{getAttr(user, 'uid')[0]}</div>
                    </td>
                    <td className="px-6 py-4 whitespace-nowrap text-zinc-400">
                      {getAttr(user, 'mail')[0] || '-'}
                    </td>
                    <td className="px-6 py-4 whitespace-nowrap">
                      <div className="flex flex-wrap gap-1">
                        {locked && (
                          <span className="px-2 py-1 text-xs rounded-full bg-orange-500/20 text-orange-400">
                            Locked
                          </span>
                        )}
                        <span className={`px-2 py-1 text-xs rounded-full ${
                          disabled 
                            ? 'bg-red-500/20 text-red-400' 
                            : 'bg-green-500/20 text-green-400'
                        }`}>
                          {disabled ? 'Disabled' : 'Active'}
                        </span>
                      </div>
                    </td>
                    <td className="px-6 py-4">
                      {userGroups.length > 0 ? (
                        <div className="flex flex-wrap gap-1">
                          {userGroups.map(gdn => (
                            <span key={gdn} className="px-2 py-0.5 bg-zinc-700 text-zinc-300 text-xs rounded">
                              {entryName(gdn)}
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
                          <button
                            onClick={() => handleUnlock(user)}
                            className="text-orange-400 hover:text-orange-300"
                            title="Unlock account"
                          >
                            <Unlock className="w-4 h-4" />
                          </button>
                        )}
                        <button
                          onClick={() => handleToggleStatus(user)}
                          className={disabled ? 'text-green-400 hover:text-green-300' : 'text-yellow-400 hover:text-yellow-300'}
                          title={disabled ? 'Enable user' : 'Disable user'}
                        >
                          {disabled ? <UserCheck className="w-4 h-4" /> : <UserX className="w-4 h-4" />}
                        </button>
                        <button
                          onClick={() => openMoveModal(user)}
                          className="text-blue-400 hover:text-blue-300"
                          title="Move to another OU"
                        >
                          <MoveRight className="w-4 h-4" />
                        </button>
                        <button
                          onClick={() => openEditModal(user)}
                          className="text-zinc-400 hover:text-zinc-200"
                          title="Edit"
                        >
                          <Pencil className="w-4 h-4" />
                        </button>
                        <button
                          onClick={() => handleDelete(user.dn)}
                          className="text-red-400 hover:text-red-300"
                          title="Delete"
                        >
                          <Trash2 className="w-4 h-4" />
                        </button>
                      </div>
      {!loading && total > users.length && (
        <p className="mt-4 text-sm text-zinc-400">
          The first {users.length} of {total} users. Find the others with <Link to="/search" className="text-blue-500 hover:text-blue-400">Search</Link>.
        </p>
      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <Modal isOpen={showModal} onClose={() => setShowModal(false)} title={editUser ? 'Edit User' : 'Add User'}>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">User ID (uid) *</label>
            <input
              type="text"
              value={form.uid}
              onChange={(e) => setForm({ ...form, uid: e.target.value })}
              disabled={!!editUser}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500 disabled:opacity-50 disabled:cursor-not-allowed"
              placeholder="jdoe"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">First Name (givenName) *</label>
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
            <MultiSelect
              options={groupOptions}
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

      <Modal isOpen={showMoveModal} onClose={() => setShowMoveModal(false)} title="Move User">
        <div className="space-y-4">
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Current Location</label>
            <div className="px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-400 font-mono text-sm">
              {moveUser?.dn}
            </div>
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Move to</label>
            <select
              value={moveTarget}
              onChange={(e) => setMoveTarget(e.target.value)}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
            >
              <option value="">Select destination OU...</option>
              {allOUs.map(ou => (
                <option key={ou.dn} value={ou.dn}>{ou.dn}</option>
              ))}
            </select>
          </div>
          <div className="flex gap-3 pt-2">
            <button
              onClick={handleMove}
              disabled={formLoading || !moveTarget}
              className="flex-1 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-md disabled:opacity-50"
            >
              {formLoading ? 'Moving...' : 'Move'}
            </button>
            <button
              onClick={() => setShowMoveModal(false)}
              className="px-4 py-2 bg-zinc-700 text-zinc-300 rounded-md hover:bg-zinc-600"
            >
              Cancel
            </button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
