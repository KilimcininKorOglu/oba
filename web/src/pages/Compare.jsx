import { useState } from 'react';
import { CheckCircle, XCircle } from 'lucide-react';
import api from '../api/client';
import Page from '../components/Page';
import { Button, TextField } from '../components/controls';
import { useToast } from '../context/ToastContext';

function Result({ match }) {
  const Icon = match ? CheckCircle : XCircle;
  return (
    <p role="status" className={`mt-7 flex items-center gap-3 rounded-lg px-5 py-4 text-lg font-semibold text-white ${match ? 'bg-good' : 'bg-ink'}`}>
      <Icon className="size-6 shrink-0" aria-hidden="true" />
      {match ? 'The entry has this value' : 'The entry does not have this value'}
    </p>
  );
}

export default function Compare() {
  const { showToast } = useToast();
  const [form, setForm] = useState({ dn: '', attribute: '', value: '' });
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState(null);

  // A result belongs to the values it was made with.
  const field = (name) => ({
    value: form[name],
    onChange: (e) => {
      setForm({ ...form, [name]: e.target.value });
      setResult(null);
    }
  });

  const handleSubmit = async (e) => {
    e.preventDefault();
    setLoading(true);
    setResult(null);
    try {
      setResult(await api.compare(form.dn, form.attribute, form.value));
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setLoading(false);
    }
  };

  return (
    <Page title="Compare">
      <div className="max-w-2xl px-4 pt-2">
        <form onSubmit={handleSubmit} className="space-y-5">
          <TextField label="DN" required autoFocus className="font-mono" placeholder="uid=name,ou=users,dc=example,dc=com" {...field('dn')} />
          <TextField label="Attribute" required className="font-mono" placeholder="mail" {...field('attribute')} />
          <TextField label="Value" required className="font-mono" placeholder="name@example.com" {...field('value')} />
          <Button type="submit" variant="primary" disabled={loading}>{loading ? 'Comparing...' : 'Compare value'}</Button>
        </form>
        {result && <Result match={result.match} />}
      </div>
    </Page>
  );
}
