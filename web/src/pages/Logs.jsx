import { useState, useCallback, useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';
import api from '../api/client';
import ConfirmDialog from '../components/ConfirmDialog';
import Page from '../components/Page';
import Pane from '../components/Pane';
import SearchBox from '../components/SearchBox';
import Table from '../components/Table';
import { Button, Facts } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { formatDate } from '../utils/dateFormat';
import { download } from '../utils/download';
import { filled, pageOf, readOffset } from '../utils/params';
import { inputClass } from '../utils/styles';

const pageSize = 100;

const noLogs = { entries: [] };
const storageOff = {
  title: 'Log storage is off',
  description: 'Turn on logging.store in the settings of the server to keep logs.'
};

const loadStats = () => api.getLogStats();

const readFilters = (searchParams) => ({
  search: searchParams.get('search') ?? '',
  level: searchParams.get('level') ?? '',
  source: searchParams.get('source') ?? ''
});

// Each server numbers its own logs.
const logKey = ({ node, id }) => `${node} ${id}`;

const levels = { debug: 'Debug', info: 'Info', warn: 'Warning', error: 'Error' };
const levelClasses = { warn: 'font-semibold text-warning', error: 'font-semibold text-alert' };

const shownFields = ['method', 'path', 'status', 'dn', 'baseDN', 'scope', 'filter', 'code', 'error', 'results', 'changes'];

const isSet = (value) => value !== undefined && value !== null && value !== '';

const details = ({ fields = {} }) =>
  shownFields.filter(name => isSet(fields[name])).map(name => `${name}=${fields[name]}`).join('  ');

/** Returns the address of the client. REST logs have remoteAddr, LDAP logs have request_id. */
function clientOf({ source, fields = {}, request_id: requestID }) {
  if (source === 'rest' && fields.remoteAddr) {
    // "192.0.2.1:54321" or "[2001:db8::1]:54321" without the port
    return fields.remoteAddr.replace(/:\d+$/, '').replace(/^\[|\]$/g, '');
  }
  return requestID;
}

const Level = ({ level }) => <span className={levelClasses[level]}>{levels[level] ?? level}</span>;

const columns = [
  { header: 'Time', className: 'min-w-36 @2xl:whitespace-nowrap', render: ({ timestamp }) => formatDate(timestamp) },
  { header: 'Level', className: 'hidden @2xl:table-cell', render: Level },
  {
    header: 'Message',
    className: 'w-full max-w-0',
    render: (row) => (
      <>
        {levelClasses[row.level] && <span className="block @2xl:hidden"><Level level={row.level} /></span>}
        <span className="block truncate">{row.message}</span>
        <span className="block truncate font-mono text-sm text-muted">{details(row)}</span>
      </>
    )
  },
  { header: 'User', className: 'hidden max-w-48 truncate @4xl:table-cell', render: ({ user }) => user },
  { header: 'Source', className: 'hidden @5xl:table-cell', render: ({ source }) => source?.toUpperCase() },
  { header: 'Server', className: 'hidden @5xl:table-cell', render: ({ node }) => node || '' }
];

function LogPane({ log, onClose }) {
  return (
    <Pane title={log.message} subtitle={formatDate(log.timestamp)} onClose={onClose}>
      <Facts
        items={[
          ['Level', <Level key="level" level={log.level} />],
          ['Source', log.source?.toUpperCase()],
          ['Server', log.node || ''],
          ['User', log.user],
          ['Client', clientOf(log)]
        ]}
      />
      <Facts
        className="mt-6 border-t border-line pt-6 [&_dd]:font-mono [&_dd]:text-sm [&_dd]:font-normal [&_dd]:break-all"
        items={Object.entries(log.fields ?? {}).map(([name, value]) => [name, isSet(value) ? String(value) : ''])}
      />
    </Pane>
  );
}

function Stats({ stats }) {
  const count = (level) => (stats.by_level?.[level] ?? 0).toLocaleString('en');
  return (
    <p className="text-muted">
      {stats.total_entries.toLocaleString('en')} lines: {count('error')} errors, {count('warn')} warnings, {count('info')} info
    </p>
  );
}

function Filter({ label, value, options, onChange }) {
  return (
    <select aria-label={label} value={value} onChange={(e) => onChange(e.target.value)} className={`${inputClass} w-auto!`}>
      <option value="">{label}</option>
      {Object.entries(options).map(([option, name]) => <option key={option} value={option}>{name}</option>)}
    </select>
  );
}

export default function Logs() {
  const { showToast } = useToast();
  const [searchParams, setSearchParams] = useSearchParams();
  const [openLog, setOpenLog] = useState(null);
  const [showClear, setShowClear] = useState(false);

  const filters = useMemo(() => readFilters(searchParams), [searchParams]);
  const offset = readOffset(searchParams);

  const load = useCallback(async () => {
    const answer = await api.getLogs({ ...filled(filters), limit: pageSize, offset });
    if (answer.missing_nodes?.length) {
      showToast(`No logs from server ${answer.missing_nodes.join(', ')}: it does not answer`, 'warning');
    }
    return answer;
  }, [filters, offset, showToast]);
  const { data, loading, reload } = useAnswer(load);
  const answer = data ?? noLogs;
  const { data: stats, reload: reloadStats } = useAnswer(loadStats);

  /** Changes a part of the URL. A new filter starts at the first page. */
  const show = (change, options) => {
    setSearchParams(filled({ ...filters, ...change }), options);
    setOpenLog(null);
  };

  const refresh = () => {
    reload();
    reloadStats();
  };

  const handleClear = async () => {
    try {
      const { missing_nodes: missing } = await api.clearLogs();
      if (missing?.length) {
        showToast(`Logs of server ${missing.join(', ')} not cleared: it does not answer`, 'warning');
      } else {
        showToast('Logs cleared', 'success');
      }
      setOpenLog(null);
      refresh();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const handleExport = async () => {
    try {
      const { file, missing } = await api.exportLogs({ ...filled(filters), format: 'json' });
      if (missing) showToast(`No logs from server ${missing} in the file: it does not answer`, 'warning');
      download(file, 'logs.json');
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  return (
    <Page
      title="Logs"
      header={<SearchBox value={filters.search} onSearch={(search) => show({ search }, { replace: true })} placeholder="Search messages" />}
      actions={
        <>
          <Button onClick={refresh}>Refresh</Button>
          <Button onClick={handleExport}>Export JSON</Button>
          <Button variant="dangerQuiet" onClick={() => setShowClear(true)}>Clear logs</Button>
        </>
      }
      pane={openLog && <LogPane log={openLog} onClose={() => setOpenLog(null)} />}
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 pt-1 pb-3">
        <Filter label="All levels" value={filters.level} options={levels} onChange={(value) => show({ level: value })} />
        <Filter label="All sources" value={filters.source} options={{ ldap: 'LDAP', rest: 'REST' }} onChange={(value) => show({ source: value })} />
        {stats && <Stats stats={stats} />}
      </div>
      <Table
        label="Logs"
        columns={columns}
        data={answer.entries ?? []}
        rowKey={logKey}
        loading={loading}
        openKey={openLog && logKey(openLog)}
        onOpen={setOpenLog}
        empty={answer.disabled ? storageOff : { title: 'No logs found' }}
        pagination={pageOf(offset, pageSize, answer.total_count, answer.has_more)}
        onPageChange={(newOffset) => show({ offset: newOffset > 0 ? String(newOffset) : '' })}
      />
      {showClear && (
        <ConfirmDialog
          title="Clear all logs?"
          message="The logs of all servers will be deleted."
          confirmText="Clear logs"
          onClose={() => setShowClear(false)}
          onConfirm={handleClear}
        />
      )}
    </Page>
  );
}
