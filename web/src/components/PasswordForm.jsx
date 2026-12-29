import { useState } from 'react';
import api from '../api/client';
import { FormActions, TextField } from './controls';
import { useToast } from '../context/ToastContext';

/** Gives an entry a new password. */
export default function PasswordForm({ dn, onCancel, onSaved }) {
  const { showToast } = useToast();
  const [password, setPassword] = useState('');
  const [repeated, setRepeated] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e) => {
    e.preventDefault();
    if (password !== repeated) {
      setError('The two passwords are different');
      return;
    }
    setError('');
    setSaving(true);
    try {
      await api.modifyEntry(dn, [{ operation: 'replace', attribute: 'userPassword', values: [password] }]);
      showToast('Password changed', 'success');
      onSaved();
    } catch (err) {
      setError(err.message);
      setSaving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      <TextField
        label="New password"
        type="password"
        required
        autoFocus
        autoComplete="new-password"
        value={password}
        onChange={(e) => setPassword(e.target.value)}
      />
      <TextField
        label="Repeat the password"
        type="password"
        required
        autoComplete="new-password"
        value={repeated}
        onChange={(e) => setRepeated(e.target.value)}
      />
      {error && <p role="alert" className="font-medium text-alert">{error}</p>}
      <FormActions saving={saving} saveLabel="Set password" savingLabel="Saving..." onCancel={onCancel} />
    </form>
  );
}
