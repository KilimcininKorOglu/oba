import { useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import EmptyState from '../components/EmptyState';
import OrgChart from '../components/OrgChart';
import Page from '../components/Page';
import Pane from '../components/Pane';
import PersonFacts from '../components/PersonFacts';
import PersonPhoto from '../components/PersonPhoto';
import { Facts } from '../components/controls';
import { useOrgChart, useVisiblePeople } from '../hooks/useOrgChart';
import { dnKey, entryName } from '../utils/dn';
import { attributeValues } from '../utils/filter';
import { inputClass, linkClass } from '../utils/styles';
import { personName } from '../utils/userFields';

const smallCompany = 60; // Up to so many people the chart opens in full.
const peoplePerTeam = 50; // "Show more" adds as many again.

function PersonPane({ person, department, onClose }) {
  const first = (name) => attributeValues(person, name)[0];
  const search = new URLSearchParams({ q: first('uid') ?? entryName(person.dn), open: person.dn });
  return (
    <Pane title={personName(person)} onClose={onClose}>
      <PersonPhoto photo={first('jpegPhoto')} name={personName(person)} className="mb-5 size-24 text-3xl" />
      <Facts items={[['User ID', first('uid')], ['Email', first('mail')]]} />
      <PersonFacts user={person} department={department} />
      <Link to={`/users?${search}`} className={`mt-6 inline-block ${linkClass}`}>Open in Users</Link>
    </Pane>
  );
}

function DepartmentFilter({ departments, value, onChange }) {
  if (departments.length === 0) return null;
  return (
    <select aria-label="Department" value={value ?? ''} onChange={(e) => onChange(e.target.value)} className={`${inputClass} lg:max-w-72`}>
      <option value="">All departments</option>
      {departments.map(({ dn, name }) => <option key={dn} value={dn}>{name}</option>)}
    </select>
  );
}

/** Returns the keys that the chart shows, from the top down. */
function visibleKeys(teamOf, isOpen) {
  const visible = [];
  const visit = (manager, depth) => {
    for (const key of teamOf(manager).shown) {
      visible.push(key);
      if (isOpen(key, depth)) visit(key, depth + 1);
    }
  };
  visit(null, 0);
  return visible;
}

function Chart({ data, department, openDN, onSelect }) {
  const { tree, people } = data;
  const [toggled, setToggled] = useState(() => new Map());
  const [limits, setLimits] = useState(() => new Map()); // The shown people of a team, by its manager
  const chart = useRef(null);
  // Another department starts at its top, not where the last chart was scrolled to.
  useEffect(() => { chart.current?.scrollIntoView({ block: 'start', inline: 'start' }); }, []);

  const isOpen = (key, depth) => toggled.get(key) ?? (depth === 0 || tree.count <= smallCompany);
  const limitOf = (manager) => limits.get(manager) ?? peoplePerTeam;
  // Without a manager, the team is the people at the top.
  const teamOf = (manager) => {
    const team = manager === null ? tree.tops : tree.reportsOf(manager);
    return { size: team.length, shown: team.slice(0, limitOf(manager)) };
  };
  const shown = visibleKeys(teamOf, isOpen).map(tree.dnOf);
  useVisiblePeople(openDN ? [...shown, openDN] : shown, data);

  if (tree.count === 0) {
    return department
      ? <EmptyState title="Nobody in this department is on the chart" />
      : <EmptyState title="No user has a manager yet" description={<Link to="/users" className={linkClass}>Choose managers in Users</Link>} />;
  }
  return (
    <div ref={chart} className="w-max min-w-full p-2 lg:p-4">
      <OrgChart
        dnOf={tree.dnOf}
        teamOf={teamOf}
        people={people}
        departmentOf={data.departmentOf}
        openKey={openDN && dnKey(openDN)}
        isOpen={isOpen}
        onSelect={onSelect}
        onToggle={(key, open) => setToggled(new Map(toggled).set(key, open))}
        onMore={(manager) => setLimits(new Map(limits).set(manager, limitOf(manager) + peoplePerTeam))}
      />
    </div>
  );
}

export default function OrgChartPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const department = searchParams.get('department');
  const openDN = searchParams.get('open');
  const data = useOrgChart(department);
  const person = openDN && data.people.get(dnKey(openDN));

  const show = (name, value) => {
    const params = new URLSearchParams(searchParams);
    if (value) params.set(name, value);
    else params.delete(name);
    setSearchParams(params, { replace: true });
  };

  return (
    <Page
      title="Organization chart"
      header={<DepartmentFilter departments={data.departments} value={department} onChange={(dn) => show('department', dn)} />}
      pane={person && (
        <PersonPane key={person.dn} person={person} department={data.departmentOf(person)} onClose={() => show('open', null)} />
      )}
    >
      {data.tree
        ? <Chart key={department} data={data} department={department} openDN={openDN} onSelect={(dn) => show('open', dn)} />
        : <p className="p-4 text-muted">Loading...</p>}
    </Page>
  );
}
