import { useState } from 'react';
import { Plus, Trash2, Users, Pencil, MoveRight } from 'lucide-react';
import api from '../api/client';
import Header from '../components/Header';
import Modal from '../components/Modal';
import EntrySelect from '../components/EntrySelect';
import MoveEntryModal from '../components/MoveEntryModal';
import Pagination from '../components/Pagination';
import SearchBox from '../components/SearchBox';
import { useToast } from '../context/ToastContext';
import { useDirectoryPage } from '../hooks/useDirectoryPage';
import { firstValueChanges, valueChanges } from '../utils/changes';
import { entryName, escapeDNValue } from '../utils/dn';
import { attributeValues } from '../utils/filter';

const emptyForm = { cn: '', description: '', members: [] };
const searchAttributes = ['cn', 'description'];

export default function Groups() {
  const { showToast } = useToast();
  // The page changes `member`, which only this class allows.
  const { baseDN, entries: groups, loading, empty, query, pagination, reload, search, goTo } =
    useDirectoryPage({ ou: 'groups', objectClass: 'groupOfNames', searchAttributes });
  const [showModal, setShowModal] = useState(false);
  const [moveGroup, setMoveGroup] = useState(null);
  const [editGroup, setEditGroup] = useState(null);
  const [formLoading, setFormLoading] = useState(false);
  const [form, setForm] = useState(emptyForm);

  const handleDelete = async (dn) => {
    if (!confirm(`Delete group ${dn}?`)) return;
    try {
      await api.deleteEntry(dn);
      showToast('Group deleted', 'success');
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const openAddModal = () => {
    setEditGroup(null);
    setForm(emptyForm);
    setShowModal(true);
  };

  const openEditModal = (group) => {
    setEditGroup(group);
    setForm({
      cn: entryName(group.dn),
      description: attributeValues(group, 'description')[0] || '',
      members: attributeValues(group, 'member')
    });
    setShowModal(true);
  };

  const saveGroup = async () => {
    const members = form.members.length > 0 ? form.members : [`cn=admin,${baseDN}`];
    if (editGroup) {
      const changes = [
        ...firstValueChanges('description', attributeValues(editGroup, 'description'), form.description),
        ...valueChanges('member', attributeValues(editGroup, 'member'), members)
      ];
      if (changes.length > 0) await api.modifyEntry(editGroup.dn, changes);
      return;
    }
    await api.addEntry(`cn=${escapeDNValue(form.cn)},ou=groups,${baseDN}`, {
      objectClass: ['groupOfNames', 'top'],
      cn: [form.cn],
      member: members,
      ...(form.description && { description: [form.description] })
    });
  };

  const handleSubmit = async (e) => {
    e.preventDefault();
    setFormLoading(true);
    try {
      await saveGroup();
      showToast(editGroup ? 'Group updated' : 'Group created', 'success');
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

      <SearchBox value={query} onSearch={search} placeholder="Search by name or description" />

      {empty ? (
        <div className="text-center py-8 text-zinc-500">{loading ? 'Loading...' : 'No groups found'}</div>
      ) : (
        <div className={`bg-zinc-800 border border-zinc-700 rounded-lg overflow-hidden ${loading ? 'opacity-60' : ''}`}>
          <div className="overflow-x-auto">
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
                      <div className="text-sm text-zinc-500">{attributeValues(group, 'description')[0] || ''}</div>
                    </td>
                    <td className="px-6 py-4">
                      <div className="flex items-center gap-2 text-zinc-400">
                        <Users className="w-4 h-4" />
                        {attributeValues(group, 'member').length} member(s)
                      </div>
                    </td>
                    <td className="px-6 py-4 text-sm text-zinc-500 font-mono">
                      {group.dn}
                    </td>
                    <td className="px-6 py-4 whitespace-nowrap text-right">
                      <div className="flex items-center justify-end gap-2">
                        <button
                          onClick={() => setMoveGroup(group)}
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
          <Pagination pagination={pagination} count={groups.length} onPageChange={goTo} />
        </div>
      )}

      <Modal isOpen={showModal} onClose={() => setShowModal(false)} title={editGroup ? 'Edit Group' : 'Add Group'}>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label className="block text-sm font-medium text-zinc-300 mb-1">Group Name (cn) *</label>
            <input
              type="text"
              required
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
            <EntrySelect
              base={`ou=users,${baseDN}`}
              objectClass="person"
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

      {moveGroup && (
        <MoveEntryModal entry={moveGroup} kind="Group" base={`ou=groups,${baseDN}`} onClose={() => setMoveGroup(null)} onMoved={reload} />
      )}
    </div>
  );
}
