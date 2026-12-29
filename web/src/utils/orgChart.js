import { dnKey } from './dn';

/** Returns everybody who has a manager or is one, by the key of the DN. */
function peopleOf(links) {
  const people = new Map(links.map(({ dn, manager }) => [dnKey(dn), { dn, manager: dnKey(manager) }]));
  for (const { manager } of links) {
    const key = dnKey(manager);
    if (!people.has(key)) people.set(key, { dn: manager, manager: null });
  }
  return people;
}

/**
 * Arranges people by their managers. `links` holds the DN and the manager of each
 * person with a manager. `isShown(key)` leaves people out. Who then has no manager
 * stands at the top.
 *
 * Everybody comes once. When people manage each other in a circle, the first one of
 * them stands at the top.
 */
export function buildTree(links, isShown) {
  const people = peopleOf(links);
  for (const key of people.keys()) {
    if (!isShown(key)) people.delete(key);
  }
  const reports = new Map();
  for (const [key, { manager }] of people) {
    if (!people.has(manager)) continue;
    if (!reports.has(manager)) reports.set(manager, []);
    reports.get(manager).push(key);
  }

  const placed = new Set();
  const place = (top) => {
    const waiting = [top];
    placed.add(top);
    while (waiting.length > 0) {
      const key = waiting.pop();
      const below = (reports.get(key) ?? []).filter(report => !placed.has(report));
      reports.set(key, below);
      below.forEach(report => placed.add(report));
      waiting.push(...below);
    }
    return top;
  };
  const tops = [...people].filter(([, { manager }]) => !people.has(manager)).map(([key]) => place(key));
  for (const key of people.keys()) {
    if (!placed.has(key)) tops.push(place(key));
  }
  return { tops, count: people.size, dnOf: (key) => people.get(key).dn, reportsOf: (key) => reports.get(key) ?? [] };
}
