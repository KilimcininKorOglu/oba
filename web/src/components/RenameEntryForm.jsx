import { useState } from 'react';
import api from '../api/client';
import { CheckField, FormActions, TextField } from './controls';
import { useToast } from '../context/ToastContext';

/** Gives an entry another name, another parent, or both. */
export default function RenameEntryForm({ dn, onCancel, onMoved }) {
  const { showToast } = useToast();
  const [form, setForm] = useState({ newRDN: '', newSuperior: '', deleteOldRDN: true });
  const [moving, setMoving] = useState(false);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setMoving(true);
    try {
      await api.moveEntry(dn, form.newRDN, form.deleteOldRDN, form.newSuperior || null);
      showToast('Entry moved', 'success');
      onMoved();
    } catch (err) {
      showToast(err.message, 'error');
      setMoving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      <TextField
        label="New name (RDN)"
        required
        autoFocus
        className="font-mono"
        placeholder="cn=new-name"
        value={form.newRDN}
        onChange={(e) => setForm({ ...form, newRDN: e.target.value })}
      />
      <TextField
        label="New parent (DN)"
        optional
        className="font-mono"
        placeholder="ou=users,dc=example,dc=com"
        value={form.newSuperior}
        onChange={(e) => setForm({ ...form, newSuperior: e.target.value })}
      />
      <CheckField
        label="Remove the old name from the attributes"
        checked={form.deleteOldRDN}
        onChange={(e) => setForm({ ...form, deleteOldRDN: e.target.checked })}
      />
      <FormActions saving={moving} saveLabel="Move entry" savingLabel="Moving..." onCancel={onCancel} />
    </form>
  );
}
