import { useState, useEffect } from 'react';
import { Link } from 'react-router-dom';
import { Plus, Trash2, Users, Pencil, MoveRight } from 'lucide-react';
import api from '../api/client';
import Header from '../components/Header';
import Modal from '../components/Modal';
import MultiSelect from '../components/MultiSelect';
import { useToast } from '../context/ToastContext';
import { entryName, escapeDNValue, sameDN, splitDN } from '../utils/dn';

export default function Groups() {
  const { showToast } = useToast();
  const [groups, setGroups] = useState([]);
  const [allUsers, setAllUsers] = useState([]);
  const [total, setTotal] = useState(0); // Also those that the page does not show
  const [allOUs, setAllOUs] = useState([]);
  const [loading, setLoading] = useState(true);
  const [baseDN, setBaseDN] = useState('');
  const [showModal, setShowModal] = useState(false);
  const [showMoveModal, setShowMoveModal] = useState(false);
  const [moveGroup, setMoveGroup] = useState(null);
  const [moveTarget, setMoveTarget] = useState('');
  const [editGroup, setEditGroup] = useState(null);
  const [formLoading, setFormLoading] = useState(false);
  const [form, setForm] = useState({ cn: '', description: '', members: [] });

  const fetchData = async () => {
    setLoading(true);
    try {
      const config = await api.getConfig();
      const base = config?.directory?.baseDN || 'dc=example,dc=com';
      setBaseDN(base);

      const [groupsData, usersData, ousData] = await Promise.all([
        api.searchEntries({
          baseDN: `ou=groups,${base}`,
          scope: 'sub',
          // The page changes `member`, which only this class allows.
          filter: '(objectClass=groupOfNames)',
          limit: 1000
        }),
        api.searchEntries({
          baseDN: `ou=users,${base}`,
          scope: 'sub',
          filter: '(objectClass=person)',
          limit: 1000
        }),
        api.searchEntries({
          baseDN: base,
          scope: 'sub',
          filter: '(objectClass=organizationalUnit)',
          limit: 1000
        })
      ]);

      setGroups(groupsData.entries || []);
      setAllUsers(usersData.entries || []);
      setTotal(groupsData.totalCount || 0);
      setAllOUs(ousData.entries || []);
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
    if (!confirm(`Delete group ${dn}?`)) return;
    try {
      await api.deleteEntry(dn);
      showToast('Group deleted', 'success');
      fetchData();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const openMoveModal = (group) => {
    setMoveGroup(group);
    setMoveTarget('');
    setShowMoveModal(true);
  };

  const handleMove = async () => {
    if (!moveGroup || !moveTarget) return;
    setFormLoading(true);
    try {
      const rdn = splitDN(moveGroup.dn)[0];
      await api.moveEntry(moveGroup.dn, rdn, moveTarget);
      showToast('Group moved successfully', 'success');
      setShowMoveModal(false);
      setMoveGroup(null);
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

  // The list of users offers their own DNs, and a member can have another spelling.
  const memberDNs = (group) =>
    getAttr(group, 'member').map(member => allUsers.find(user => sameDN(user.dn, member))?.dn || member);

  const openAddModal = () => {
    setEditGroup(null);
    setForm({ cn: '', description: '', members: [] });
    setShowModal(true);
  };

  const openEditModal = (group) => {
    setEditGroup(group);
    setForm({
      cn: entryName(group.dn),
      description: getAttr(group, 'description')[0] || '',
      members: memberDNs(group)
    });
    setShowModal(true);
  };

  const handleSubmit = async (e) => {
    e.preventDefault();
    if (!form.cn) {
      showToast('Group name is required', 'error');
      return;
    }

    setFormLoading(true);
    try {
      const members = form.members.length > 0 ? form.members : [`cn=admin,${baseDN}`];

      if (editGroup) {
        const modifications = [
          // A replace without values removes the attribute and allows that it is missing.
          { operation: 'replace', attribute: 'description', values: form.description ? [form.description] : [] },
          { operation: 'replace', attribute: 'member', values: members },
        ];

        await api.modifyEntry(editGroup.dn, modifications);
        showToast('Group updated', 'success');
      } else {
        const dn = `cn=${escapeDNValue(form.cn)},ou=groups,${baseDN}`;
        await api.addEntry(dn, {
          objectClass: ['groupOfNames', 'top'],
          cn: [form.cn],
          member: members,
          ...(form.description && { description: [form.description] })
        });
        showToast('Group created', 'success');
      }
      setShowModal(false);
      setForm({ cn: '', description: '', members: [] });
      setEditGroup(null);
      fetchData();
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setFormLoading(false);
    }
  };

  const userOptions = allUsers.map(user => ({
    value: user.dn,
    label: `${getAttr(user, 'cn')[0] || entryName(user.dn)} (${entryName(user.dn)})`
  }));

  return (
    <div>
      <Header 
        title="Groups" 
        actions={
          <button
            onClick={openAddModal}
            className="flex items-center gap-2 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-lg"
          >
            <Plus className="w-4 h-4" />
            Add Group
          </button>
        }
      />

      {loading ? (
        <div className="text-center py-8 text-zinc-500">Loading...</div>
      ) : groups.length === 0 ? (
        <div className="text-center py-8 text-zinc-500">No groups found</div>
      ) : (
        <div className="bg-zinc-800 border border-zinc-700 rounded-lg overflow-hidden">
          <table className="min-w-full divide-y divide-zinc-700">
            <thead className="bg-zinc-900">
              <tr>
                <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">Name</th>
                <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">Members</th>
                <th className="px-6 py-3 text-left text-xs font-medium text-zinc-400 uppercase">DN</th>
                <th className="px-6 py-3 text-right text-xs font-medium text-zinc-400 uppercase">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-zinc-700">
              {groups.map((group) => (
                <tr key={group.dn} className="hover:bg-zinc-700/50">
                  <td className="px-6 py-4 whitespace-nowrap">
                    <div className="font-medium text-zinc-100">{entryName(group.dn)}</div>
                    <div className="text-sm text-zinc-500">{getAttr(group, 'description')[0] || ''}</div>
                  </td>
                  <td className="px-6 py-4">
                    <div className="flex items-center gap-2 text-zinc-400">
                      <Users className="w-4 h-4" />
                      {getAttr(group, 'member').length} member(s)
                    </div>
                  </td>
                  <td className="px-6 py-4 text-sm text-zinc-500 font-mono">
                    {group.dn}
                  </td>
                  <td className="px-6 py-4 whitespace-nowrap text-right">
                    <div className="flex items-center justify-end gap-2">
                      <button
                        onClick={() => openMoveModal(group)}
                        className="text-blue-400 hover:text-blue-300"
                        title="Move to another OU"
                      >
                        <MoveRight className="w-4 h-4" />
                      </button>
                      <button
                        onClick={() => openEditModal(group)}
                        className="text-zinc-400 hover:text-zinc-200"
                        title="Edit"
                      >
                        <Pencil className="w-4 h-4" />
                      </button>
                      <button
                        onClick={() => handleDelete(group.dn)}
                        className="text-red-400 hover:text-red-300"
                        title="Delete"
                      >
                        <Trash2 className="w-4 h-4" />
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      {!loading && total > groups.length && (
        <p className="mt-4 text-sm text-zinc-400">
          The first {groups.length} of {total} groups. Find the others with <Link to="/search" className="text-blue-500 hover:text-blue-400">Search</Link>.
        </p>
      )}
      )}

      <Modal isOpen={showModal} onClose={() => setShowModal(false)} title={editGroup ? 'Edit Group' : 'Add Group'}>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Group Name (cn) *</label>
            <input
              type="text"
              value={form.cn}
              onChange={(e) => setForm({ ...form, cn: e.target.value })}
              disabled={!!editGroup}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500 disabled:opacity-50 disabled:cursor-not-allowed"
              placeholder="developers"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Description</label>
            <input
              type="text"
              value={form.description}
              onChange={(e) => setForm({ ...form, description: e.target.value })}
              className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
              placeholder="Development team"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Members</label>
            <MultiSelect
              options={userOptions}
              value={form.members}
              onChange={(members) => setForm({ ...form, members })}
              placeholder="Select members..."
            />
          </div>
          {!editGroup && (
            <div className="text-sm text-zinc-500">
              DN: <span className="font-mono text-zinc-400">cn={form.cn || '...'},ou=groups,{baseDN}</span>
            </div>
          )}
          <div className="flex gap-3 pt-2">
            <button
              type="submit"
              disabled={formLoading}
              className="flex-1 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-md disabled:opacity-50"
            >
              {formLoading ? (editGroup ? 'Updating...' : 'Creating...') : (editGroup ? 'Update Group' : 'Create Group')}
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

      <Modal isOpen={showMoveModal} onClose={() => setShowMoveModal(false)} title="Move Group">
        <div className="space-y-4">
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Current Location</label>
            <div className="px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-400 font-mono text-sm">
              {moveGroup?.dn}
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
