import { Link } from 'react-router-dom';
import { Facts } from './controls';
import { entryName } from '../utils/dn';
import { attributeValues } from '../utils/filter';
import { linkClass } from '../utils/styles';
import { addressFields, contactFields, linuxFields, workFields } from '../utils/userFields';

/**
 * The optional facts of a person, in the order of the form. Empty parts are left out.
 * `department` is the name of the group of the department, for a member of one.
 */
export default function PersonFacts({ user, department }) {
  const first = (name) => attributeValues(user, name)[0];
  const pairs = (fields) => fields.map(({ name, label }) => [label, first(name)]);
  const manager = first('manager');
  const parts = [
    ['Contact', pairs(contactFields)],
    ['Work', [
      ...pairs(workFields),
      ['Department', department ?? first('departmentNumber')],
      ['Manager', manager && (
        <Link to={`/entries/${encodeURIComponent(manager)}`} className={linkClass}>{entryName(manager)}</Link>
      )]
    ]],
    ['Address', pairs(addressFields)],
    ['Linux account', pairs(linuxFields)]
  ];
  return parts.filter(([, items]) => items.some(([, value]) => value)).map(([title, items]) => (
    <section key={title} className="mt-6">
      <h3 className="mb-2 text-[17px] font-semibold">{title}</h3>
      <Facts items={items} />
    </section>
  ));
}
