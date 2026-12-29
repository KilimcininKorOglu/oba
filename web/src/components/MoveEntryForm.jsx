import { useState, useEffect } from 'react';
import api from '../api/client';
import { FormActions, SelectField } from './controls';
import { useToast } from '../context/ToastContext';
import { parentDN, splitDN } from '../utils/dn';

/**
 * Moves an entry to another organizational unit at or below `base`, because the
 * server refuses a user or a group in another place.
 */
export default function MoveEntryForm({ entry, kind, base, onCancel, onMoved }) {
  const { showToast } = useToast();
  const [units, setUnits] = useState([]);
  const [target, setTarget] = useState('');
  const [moving, setMoving] = useState(false);

  useEffect(() => {
    api.searchEntries({ baseDN: base, scope: 'sub', filter: '(objectClass=organizationalUnit)', attributes: 'ou' })
      .then(data => setUnits(data.entries), err => showToast(err.message, 'error'));
  }, [base, showToast]);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setMoving(true);
    try {
      await api.moveEntry(entry.dn, splitDN(entry.dn)[0], true, target);
      showToast(`${kind} moved`, 'success');
      onMoved();
    } catch (err) {
      showToast(err.message, 'error');
      setMoving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      <div>
        <p className="mb-1.5 font-medium">Current location</p>
        <p className="font-mono text-sm break-all text-muted">{parentDN(entry.dn)}</p>
      </div>
      <SelectField label="New location" required value={target} onChange={(e) => setTarget(e.target.value)}>
        <option value="">Select a location</option>
        {units.map(({ dn }) => <option key={dn} value={dn}>{dn}</option>)}
      </SelectField>
      <FormActions
        saving={moving}
        saveLabel={`Move ${kind.toLowerCase()}`}
        savingLabel="Moving..."
        onCancel={onCancel}
      />
    </form>
  );
}
