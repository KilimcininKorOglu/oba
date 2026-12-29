import { useState, useEffect } from 'react';
import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import Page from '../components/Page';
import Table from '../components/Table';
import { Button, SelectField, TextField } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { download } from '../utils/download';
import { filled, pageOf } from '../utils/params';

const defaultLimit = 100;
const shownAttributes = 4;

const emptyForm = { baseDN: '', scope: 'sub', filter: '', attributes: '', limit: String(defaultLimit), offset: '0', timeLimit: '' };

function attributeNames({ attributes = {} }) {
  const names = Object.keys(attributes);
  return names.slice(0, shownAttributes).join(', ') + (names.length > shownAttributes ? '...' : '');
}

const columns = [
  { header: 'DN', render: ({ dn }) => <span className="font-mono text-sm break-all">{dn}</span> },
  {
    header: 'Attributes',
    className: 'hidden @3xl:table-cell',
    render: (entry) => <span className="text-muted">{attributeNames(entry)}</span>
  }
];

function Results({ results, loading, onPageChange }) {
  const navigate = useNavigate();
  const exportJSON = () => download(
    new Blob([JSON.stringify(results.entries, null, 2)], { type: 'application/json' }),
    'ldap-search-results.json'
  );
  return (
    <section>
      <div className="mt-6 flex min-h-11 items-center justify-between gap-4 px-4">
        <h2 className="text-xl font-bold">Results</h2>
        {results.entries.length > 0 && <Button onClick={exportJSON}>Export JSON</Button>}
      </div>
      <Table
        label="Results"
        columns={columns}
        data={results.entries}
        rowKey={({ dn }) => dn}
        loading={loading}
        onOpen={({ dn }) => navigate(`/entries/${encodeURIComponent(dn)}`)}
        empty={{ title: 'No entries found' }}
        pagination={pageOf(results.offset || 0, results.limit || defaultLimit, results.totalCount, results.hasMore)}
        onPageChange={onPageChange}
      />
    </section>
  );
}

export default function Search() {
  const { showToast } = useToast();
  const [form, setForm] = useState(emptyForm);
  const [results, setResults] = useState(null);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    api.getBaseDN().then(
      (baseDN) => setForm(typed => ({ ...typed, baseDN: typed.baseDN || baseDN })),
      (err) => showToast(err.message, 'error')
    );
  }, [showToast]);

  const field = (name) => ({
    value: form[name],
    onChange: (e) => setForm({ ...form, [name]: e.target.value })
  });

  const search = async (params) => {
    setLoading(true);
    try {
      setResults(await api.searchEntries(filled(params)));
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setLoading(false);
    }
  };

  const handleSubmit = (e) => {
    e.preventDefault();
    search(form);
  };

  const handlePageChange = (newOffset) => {
    const params = { ...form, offset: String(Math.max(0, newOffset)) };
    setForm(params);
    search(params);
  };

  return (
    <Page title="Search">
      <form onSubmit={handleSubmit} className="space-y-4 px-4 pt-2">
        <div className="grid gap-4 @2xl:grid-cols-2">
          <TextField label="Filter" optional autoFocus className="font-mono" placeholder="(objectClass=*)" {...field('filter')} />
          <TextField label="Attributes" optional className="font-mono" placeholder="cn,mail,sn" {...field('attributes')} />
          <TextField label="Base DN" required className="font-mono" {...field('baseDN')} />
          <SelectField label="Scope" {...field('scope')}>
            <option value="base">Only the base entry</option>
            <option value="one">One level below</option>
            <option value="sub">Base entry and all levels below</option>
          </SelectField>
        </div>
        <div className="flex flex-wrap items-end gap-4 *:min-w-28 *:flex-1 @2xl:*:max-w-44">
          <TextField label="Limit" type="number" min="1" {...field('limit')} />
          <TextField label="Offset" type="number" min="0" {...field('offset')} />
          <TextField label="Time limit (seconds)" type="number" min="0" {...field('timeLimit')} />
          <Button type="submit" variant="primary" disabled={loading}>{loading ? 'Searching...' : 'Search'}</Button>
        </div>
      </form>
      {results && <Results results={{ ...results, entries: results.entries ?? [] }} loading={loading} onPageChange={handlePageChange} />}
    </Page>
  );
}
