import { Link } from 'react-router-dom';
import { ChevronRight } from 'lucide-react';
import { splitDN } from '../utils/dn';
import { linkClass } from '../utils/styles';

/** Returns the levels of a DN from the top. The domain parts at its end are one level. */
function levels(dn) {
  const parts = splitDN(dn);
  let top = parts.length - 1;
  while (top > 0 && /^\s*dc=/i.test(parts[top - 1])) top--;
  return parts.slice(0, top + 1)
    .map((label, i) => (i === top ? { label: parts.slice(top).join(','), dn: parts.slice(top).join(',') } : { label, dn: parts.slice(i).join(',') }))
    .reverse();
}

/** The way to an entry. Each level opens the list of the entries below it. */
export default function Breadcrumbs({ dn }) {
  const all = levels(dn);
  return (
    <nav aria-label="Location" className="px-4 pt-2 pb-3">
      <ol className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
        {all.map((level, i) => (
          <li key={level.dn} className="flex min-w-0 items-center gap-1.5">
            {i > 0 && <ChevronRight className="size-4 shrink-0 text-edge" aria-hidden="true" />}
            {i === all.length - 1
              ? <span aria-current="location" className="break-all">{level.label}</span>
              : <Link to={`/entries?${new URLSearchParams({ baseDN: level.dn })}`} className={`break-all ${linkClass}`}>{level.label}</Link>}
          </li>
        ))}
      </ol>
    </nav>
  );
}
