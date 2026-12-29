import { useState, useEffect } from 'react';
import api from '../api/client';
import Modal from './Modal';
import { useToast } from '../context/ToastContext';
import { splitDN } from '../utils/dn';

/**
 * Moves an entry to another organizational unit at or below `base`, because the
 * server refuses a user or a group in another place. Render it only while it is
 * open.
 */
export default function MoveEntryModal({ entry, kind, base, onClose, onMoved }) {
  const { showToast } = useToast();
  const [units, setUnits] = useState([]);
  const [target, setTarget] = useState('');
  const [moving, setMoving] = useState(false);

  useEffect(() => {
    api.searchEntries({ baseDN: base, scope: 'sub', filter: '(objectClass=organizationalUnit)', attributes: 'ou' })
      .then(data => setUnits(data.entries), err => showToast(err.message, 'error'));
  }, [base, showToast]);

  const handleMove = async () => {
    setMoving(true);
    try {
      await api.moveEntry(entry.dn, splitDN(entry.dn)[0], true, target);
      showToast(`${kind} moved successfully`, 'success');
      onClose();
      onMoved();
    } catch (err) {
      showToast(err.message, 'error');
      setMoving(false);
    }
  };

  return (
    <Modal isOpen onClose={onClose} title={`Move ${kind}`}>
      <div className="space-y-4">
        <div>
          <label className="block text-sm font-medium text-zinc-300 mb-1">Current Location</label>
          <div className="px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-400 font-mono text-sm break-all">
            {entry.dn}
          </div>
        </div>
        <div>
          <label className="block text-sm font-medium text-zinc-300 mb-1">Move to</label>
          <select
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            className="w-full px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md text-zinc-100 focus:outline-none focus:border-blue-500"
          >
            <option value="">Select destination OU...</option>
            {units.map(({ dn }) => (
              <option key={dn} value={dn}>{dn}</option>
            ))}
          </select>
        </div>
        <div className="flex gap-3 pt-2">
          <button
            onClick={handleMove}
            disabled={moving || !target}
            className="flex-1 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-md disabled:opacity-50"
          >
            {moving ? 'Moving...' : 'Move'}
          </button>
          <button onClick={onClose} className="px-4 py-2 bg-zinc-700 text-zinc-300 rounded-md hover:bg-zinc-600">
            Cancel
          </button>
        </div>
      </div>
    </Modal>
  );
}
