import { ChevronDown } from 'lucide-react';
import PersonPhoto from './PersonPhoto';
import { Button } from './controls';
import { entryName } from '../utils/dn';
import { attributeValues } from '../utils/filter';
import { personName } from '../utils/userFields';

function Person({ person, dn, department, selected, reports, isOpen, onSelect, onToggle }) {
  const name = person ? personName(person) : entryName(dn);
  const first = (attribute) => person && attributeValues(person, attribute)[0];
  return (
    <div className={`flex h-20 w-66 items-stretch rounded-lg ${selected ? 'bg-section-tint ring-2 ring-ink ring-inset' : 'bg-pane'}`}>
      <button type="button" aria-pressed={selected} onClick={onSelect} className="flex min-w-0 flex-1 items-center gap-3 rounded-lg pl-3 text-left">
        <PersonPhoto photo={first('jpegPhoto')} name={name} className="size-13" />
        <span className={`min-w-0 leading-snug ${person ? '' : 'opacity-50'}`}>
          <span className="block truncate font-semibold" title={name}>{name}</span>
          <span className="block truncate text-sm" title={first('title')}>{first('title')}</span>
          <span className="block truncate text-sm text-muted">{department}</span>
        </span>
      </button>
      {reports > 0 ? (
        <button
          type="button"
          aria-expanded={isOpen}
          aria-label={`${isOpen ? 'Hide' : 'Show'} the ${reports} people who report to ${name}`}
          onClick={onToggle}
          className="flex w-11 shrink-0 flex-col items-center justify-center rounded-lg text-sm text-muted hover:text-ink"
        >
          {reports}
          <ChevronDown className={`size-5 transition-transform duration-100 ${isOpen ? 'rotate-180' : ''}`} aria-hidden="true" />
        </button>
      ) : <span className="w-3 shrink-0" />}
    </div>
  );
}

function Branch({ id, depth, chart }) {
  const { dnOf, teamOf, people, departmentOf, openKey, isOpen, onSelect, onToggle } = chart;
  const { size } = teamOf(id);
  const open = size > 0 && isOpen(id, depth);
  return (
    <li>
      <Person
        person={people.get(id)}
        department={people.get(id) && departmentOf(people.get(id))}
        dn={dnOf(id)}
        selected={id === openKey}
        reports={size}
        isOpen={open}
        onSelect={() => onSelect(dnOf(id))}
        onToggle={() => onToggle(id, !open)}
      />
      {open && <ul><Team manager={id} depth={depth + 1} chart={chart} /></ul>}
    </li>
  );
}

function Team({ manager, depth, chart }) {
  const { size, shown } = chart.teamOf(manager);
  return (
    <>
      {shown.map(id => <Branch key={id} id={id} depth={depth} chart={chart} />)}
      {size > shown.length && (
        <li><Button className="my-4.5" onClick={() => chart.onMore(manager)}>Show more</Button></li>
      )}
    </>
  );
}

/**
 * Draws people, each manager before the own team. `teamOf(manager)` gives the size
 * of a team and the keys of the people to show, and for null those at the top.
 */
export default function OrgChart(chart) {
  return (
    <ul className="org-chart" aria-label="Organization chart">
      <Team manager={null} depth={0} chart={chart} />
    </ul>
  );
}
