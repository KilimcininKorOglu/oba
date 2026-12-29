import { useState, useEffect, useCallback } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { ListTree, Trash2 } from 'lucide-react';
import api from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import ConfirmDialog from '../components/ConfirmDialog';
import Page from '../components/Page';
import Table from '../components/Table';
import { IconButton } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { splitDN } from '../utils/dn';
import { pageOf, readOffset } from '../utils/params';
import { buttonClass } from '../utils/styles';

const pageSize = 20;

export default function Entries() {
  const [searchParams, setSearchParams] = useSearchParams();
  const navigate = useNavigate();
  const { showToast } = useToast();
  const [toDelete, setToDelete] = useState(null);

  const baseDN = searchParams.get('baseDN') || '';
  const offset = readOffset(searchParams);

  useEffect(() => {
    if (baseDN) return;
    api.getConfig().then(
      (config) => setSearchParams({ baseDN: config.directory.baseDN }, { replace: true }),
      (err) => showToast(err.message, 'error')
    );
  }, [baseDN, setSearchParams, showToast]);

  const load = useCallback(async () => (
    baseDN ? api.searchEntries({ scope: 'one', limit: pageSize, offset, baseDN }) : null
  ), [baseDN, offset]);
  const { data, loading, reload } = useAnswer(load);

  const showBelow = (dn) => setSearchParams({ baseDN: dn });

  const handleDelete = async () => {
    try {
      await api.deleteEntry(toDelete);
      showToast('Entry deleted', 'success');
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const columns = [
    { header: 'Name', render: ({ dn }) => <span className="font-semibold break-all" title={dn}>{splitDN(dn)[0]}</span> },
    {
      header: 'Object classes',
      className: 'hidden @2xl:table-cell',
      render: ({ attributes }) => <span className="text-muted">{attributes?.objectClass?.join(', ')}</span>
    },
    {
      header: '',
      className: 'w-26',
      render: ({ dn }) => (
        <div className="flex justify-end">
          <IconButton icon={ListTree} label="Show entries below" onClick={() => showBelow(dn)} />
          <IconButton icon={Trash2} label="Delete entry" danger onClick={() => setToDelete(dn)} />
        </div>
      )
    }
  ];

  return (
    <Page title="Entries" actions={<Link to="/entries/new" className={buttonClass('primary')}>Add entry</Link>}>
      {baseDN && <Breadcrumbs dn={baseDN} />}
      <Table
        label="Entries"
        columns={columns}
        data={data?.entries}
        rowKey={({ dn }) => dn}
        loading={loading || !baseDN}
        onOpen={({ dn }) => navigate(`/entries/${encodeURIComponent(dn)}`)}
        empty={{ title: 'No entries here', description: 'There are no entries below this level, or you may not see them.' }}
        pagination={pageOf(offset, pageSize, data?.totalCount, data?.hasMore)}
        onPageChange={(newOffset) => setSearchParams({ baseDN, offset: String(Math.max(0, newOffset)) })}
      />
      {toDelete && (
        <ConfirmDialog
          title="Delete this entry?"
          message={`${toDelete} will be deleted.`}
          confirmText="Delete entry"
          onClose={() => setToDelete(null)}
          onConfirm={handleDelete}
        />
      )}
    </Page>
  );
}
