import { Fragment, useState, useEffect } from 'react';
import { Link } from 'react-router-dom';
import api from '../api/client';
import Page from '../components/Page';
import { Button, Facts } from '../components/controls';
import { setServerTimezone, formatDate, formatRelativeTime } from '../utils/dateFormat';
import { linkClass } from '../utils/styles';

const refreshInterval = 5000;

function formatUptime(uptime) {
  const match = uptime?.match(/^(?:(\d+)h)?(?:(\d+)m)?(?:[\d.]+s)?$/);
  if (!match) return uptime;

  const hours = parseInt(match[1] || '0', 10);
  const minutes = parseInt(match[2] || '0', 10);
  if (hours > 24) return `${Math.floor(hours / 24)}d ${hours % 24}h ${minutes}m`;
  return hours > 0 ? `${hours}h ${minutes}m` : `${minutes}m`;
}

function formatBytes(bytes) {
  if (!bytes) return '0 B';
  const sizes = ['B', 'KB', 'MB', 'GB'];
  const i = Math.floor(Math.log(bytes) / Math.log(1024));
  return `${parseFloat((bytes / 1024 ** i).toFixed(1))} ${sizes[i]}`;
}

const formatNumber = (number) => (number ?? 0).toLocaleString('en');

/** Loads all parts. A part that fails keeps its last values and stands in `unavailable`. */
async function loadParts() {
  const [stats, activities, cluster] = await Promise.allSettled([
    api.getStats(),
    api.getActivities(10),
    api.getClusterStatus()
  ]);

  const loaded = {};
  const unavailable = [];
  if (stats.status === 'fulfilled') loaded.stats = stats.value;
  else unavailable.push('server statistics');

  if (activities.status === 'fulfilled') loaded.activities = activities.value.activities || [];
  else if (activities.reason?.status === 403) loaded.activities = null; // Only an administrator may read them.
  else unavailable.push('recent activity');

  if (cluster.status === 'fulfilled') loaded.cluster = cluster.value;
  else unavailable.push('cluster status');

  return { ...loaded, unavailable };
}

function Count({ label, value, alert = false }) {
  return (
    <div className={`flex items-center justify-between gap-4 rounded-lg px-5 py-2.5 @lg:block @lg:py-4 ${alert ? 'bg-alert text-white' : 'bg-section-tint'}`}>
      <dt>{label}</dt>
      <dd className="text-2xl leading-tight font-bold @lg:text-[40px]">{formatNumber(value)}</dd>
    </div>
  );
}

function AccountCounts({ security }) {
  return (
    <dl className="grid gap-3 @lg:grid-cols-3">
      <Count label="Locked accounts" value={security?.lockedAccounts} alert={security?.lockedAccounts > 0} />
      <Count label="Disabled accounts" value={security?.disabledAccounts} />
      <Count label="Failed logins in 24 hours" value={security?.failedLogins24h} />
    </dl>
  );
}

const roleOf = (id, { nodeId, leaderId, state }) => {
  if (id === leaderId) return 'Leader';
  return id === nodeId ? state : 'follower';
};

function ClusterServers({ cluster }) {
  return (
    <section className="mt-9">
      <h2 className="mb-2 text-xl font-bold">Cluster</h2>
      <table className="w-full">
        <thead>
          <tr className="text-left text-sm text-muted">
            <th scope="col" className="h-9 pr-4 font-normal">Server</th>
            <th scope="col" className="h-9 pr-4 font-normal">Address</th>
            <th scope="col" className="h-9 font-normal">Role</th>
          </tr>
        </thead>
        <tbody>
          {cluster.peers?.map(({ id, addr }) => (
            <tr key={id} className="h-12 border-t border-line">
              <td className="py-1.5 pr-4 font-semibold">
                {id}
                {id === cluster.nodeId && <span className="font-normal text-muted"> (answers this page)</span>}
              </td>
              <td className="pr-4 font-mono text-sm wrap-anywhere">{addr.split(/(?=:\d+$)/).map((part, i) => <Fragment key={i}>{i > 0 && <wbr />}{part}</Fragment>)}</td>
              <td className={`capitalize ${id === cluster.leaderId ? 'font-semibold' : ''}`}>{roleOf(id, cluster)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mt-2 text-muted">Term {cluster.term}, commit index {formatNumber(cluster.commitIndex)}</p>
    </section>
  );
}

function ActivityList({ activities }) {
  return (
    <section className="mt-9">
      <div className="mb-2 flex items-baseline justify-between gap-4">
        <h2 className="text-xl font-bold">Recent activity</h2>
        <Link to="/logs" className={linkClass}>Open logs</Link>
      </div>
      {activities.length === 0 && <p className="text-muted">No recent activity</p>}
      <ul>
        {activities.map(({ type, message, user, source, timestamp }, i) => (
          <li key={i} className="flex items-baseline justify-between gap-4 border-t border-line py-2.5">
            <div className="min-w-0">
              <p className={`break-words ${type?.toLowerCase() === 'error' ? 'font-semibold text-alert' : ''}`}>{message}</p>
              <p className="text-sm break-all text-muted">{[user, source?.toUpperCase()].filter(Boolean).join(', ')}</p>
            </div>
            <span className="shrink-0 text-sm text-muted">{formatRelativeTime(timestamp)}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function SideFacts({ title, items }) {
  return (
    <section className="mb-7">
      <h2 className="mb-2.5 text-[17px] font-bold">{title}</h2>
      <Facts items={items} className="[&_dd]:text-right" />
    </section>
  );
}

const serverFacts = ({ status, uptime, startTime, version, connections, requests, system }) => [
  ['Status', status === 'ok' ? 'Running' : <span key="status" className="text-alert">{status}</span>],
  ['Running for', formatUptime(uptime)],
  ['Started', formatDate(startTime)],
  ['Version', version],
  ['Connections', formatNumber(connections)],
  ['Requests', formatNumber(requests)],
  ['Memory in use', formatBytes(system?.memoryAlloc)],
  ['Memory reserved', formatBytes(system?.memorySys)],
  ['CPUs', system?.numCPU],
  ['Goroutines', formatNumber(system?.goRoutines)],
  ['GC cycles', formatNumber(system?.numGC)]
];

const operationFacts = (operations) => [
  ['Binds', formatNumber(operations?.binds)],
  ['Searches', formatNumber(operations?.searches)],
  ['Adds', formatNumber(operations?.adds)],
  ['Modifies', formatNumber(operations?.modifies)],
  ['Deletes', formatNumber(operations?.deletes)],
  ['Compares', formatNumber(operations?.compares)]
];

const storageFacts = (storage) => [
  ['Entries', formatNumber(storage?.entryCount)],
  ['Indexes', formatNumber(storage?.indexCount)],
  ['Pages in use', `${formatNumber(storage?.usedPages)} of ${formatNumber(storage?.totalPages)}`],
  ['Buffer pool', `${formatNumber(storage?.bufferPoolSize)} pages`],
  ['Dirty pages', formatNumber(storage?.dirtyPages)],
  ['Active transactions', formatNumber(storage?.activeTransactions)]
];

function Skeleton() {
  return (
    <div aria-label="Loading" className="grid gap-3 px-4 pt-3 @lg:grid-cols-3">
      {[1, 2, 3].map(i => <div key={i} className="h-28 rounded-lg bg-line" />)}
    </div>
  );
}

export default function Dashboard() {
  const [data, setData] = useState(null);
  const [refreshing, setRefreshing] = useState(false);

  const refresh = () => loadParts().then((parts) => {
    if (parts.stats?.timezone) setServerTimezone(parts.stats.timezone);
    setData(shown => ({ ...shown, ...parts }));
  });

  useEffect(() => {
    refresh();
    const interval = setInterval(refresh, refreshInterval);
    return () => clearInterval(interval);
  }, []);

  const handleRefresh = async () => {
    setRefreshing(true);
    await refresh();
    setRefreshing(false);
  };

  const { stats, activities, cluster, unavailable = [] } = data ?? {};

  return (
    <Page title="Dashboard" actions={<Button onClick={handleRefresh} disabled={refreshing}>Refresh</Button>}>
      {!data && <Skeleton />}
      {unavailable.length > 0 && (
        <p role="alert" className="mx-4 mb-4 rounded-lg bg-alert px-4 py-3 font-medium text-white">
          Not available at the moment: {unavailable.join(', ')}
        </p>
      )}
      <div className="grid gap-x-10 gap-y-8 px-2 pt-3 @4xl:grid-cols-[minmax(0,1fr)_21rem] lg:px-4">
        <div>
          {stats && <AccountCounts security={stats.security} />}
          {cluster?.enabled && <ClusterServers cluster={cluster} />}
          {activities && <ActivityList activities={activities} />}
        </div>
        {stats && (
          <div>
            <SideFacts title="Server" items={serverFacts(stats)} />
            <SideFacts title="LDAP operations" items={operationFacts(stats.operations)} />
            <SideFacts title="Storage" items={storageFacts(stats.storage)} />
          </div>
        )}
      </div>
    </Page>
  );
}
