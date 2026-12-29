import { useEffect, useMemo, useState } from 'react';
import api from '../api/client';
import { useToast } from '../context/ToastContext';
import { departmentFilter } from '../utils/department';
import { dnKey, entryName } from '../utils/dn';
import { anyValueFilter, attributeValues } from '../utils/filter';
import { buildTree } from '../utils/orgChart';
import { textAttributes } from '../utils/userFields';

const peoplePerRequest = 10; // The DNs stand in the URL.
const personAttributes = ['cn', 'uid', 'jpegPhoto', ...textAttributes].join(',');

async function loadStructure() {
  const baseDN = await api.getBaseDN();
  const [people, groups] = await Promise.all([
    api.searchEntries({
      baseDN: `ou=users,${baseDN}`, scope: 'sub', filter: '(&(objectClass=person)(manager=*))', attributes: 'manager'
    }),
    api.searchEntries({ baseDN: `ou=groups,${baseDN}`, scope: 'sub', filter: departmentFilter, attributes: 'member' })
  ]);
  const links = people.entries.map(person => ({ dn: person.dn, manager: attributeValues(person, 'manager')[0] }));
  const departments = groups.entries.map(({ dn, ...group }) => ({
    dn, name: entryName(dn), members: new Set(attributeValues(group, 'member').map(dnKey))
  }));
  return { baseDN, links: links.filter(({ manager }) => manager), departments };
}

/** Returns the name of the department with this person as a member. */
const departmentOf = (departments, dn) => departments.find(({ members }) => members.has(dnKey(dn)))?.name;

async function loadPeople(baseDN, dns) {
  const parts = [];
  for (let i = 0; i < dns.length; i += peoplePerRequest) parts.push(dns.slice(i, i + peoplePerRequest));
  const answers = await Promise.all(parts.map(part => api.searchEntries({
    baseDN: `ou=users,${baseDN}`, scope: 'sub', filter: anyValueFilter('person', 'entryDN', part), attributes: personAttributes
  })));
  return answers.flatMap(({ entries }) => entries);
}

/**
 * Loads who reports to whom, and the departments. `department` is the DN of the one
 * to show, or null for all.
 */
export function useOrgChart(department) {
  const { showToast } = useToast();
  const [structure, setStructure] = useState(null);
  // The people by the key of the DN. Null stands for a name without a person.
  const [people, setPeople] = useState(() => new Map());

  useEffect(() => {
    let current = true;
    loadStructure().then(
      (loaded) => { if (current) setStructure(loaded); },
      (err) => { if (current) showToast(err.message, 'error'); }
    );
    return () => { current = false; };
  }, [showToast]);

  const tree = useMemo(() => {
    if (!structure) return null;
    const shown = department && structure.departments.find(({ dn }) => dn === department);
    return buildTree(structure.links, (key) => people.get(key) !== null && (!shown || shown.members.has(key)));
  }, [structure, department, people]);

  const departments = structure?.departments ?? [];
  return {
    tree, people, setPeople, departments, baseDN: structure?.baseDN,
    departmentOf: (person) => departmentOf(departments, person.dn) ?? attributeValues(person, 'departmentNumber')[0]
  };
}

/** Loads the people with these DNs who are not in `people` yet. */
export function useVisiblePeople(dns, { people, setPeople, baseDN }) {
  const { showToast } = useToast();
  const missing = JSON.stringify(dns.filter(dn => !people.has(dnKey(dn))));

  useEffect(() => {
    const wanted = JSON.parse(missing);
    if (!baseDN || wanted.length === 0) return;
    loadPeople(baseDN, wanted).then(
      (found) => setPeople(known => new Map([
        ...known,
        ...wanted.map(dn => [dnKey(dn), null]),
        ...found.map(person => [dnKey(person.dn), person])
      ])),
      (err) => showToast(err.message, 'error')
    );
  }, [missing, baseDN, setPeople, showToast]);
}
