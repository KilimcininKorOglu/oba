/** The menu. Each section has its own color in index.css. */
export const sections = [
  {
    name: 'daily',
    items: [
      { to: '/', label: 'Dashboard' },
      { to: '/users', label: 'Users' },
      { to: '/groups', label: 'Groups' },
      { to: '/org-chart', label: 'Organization chart' }
    ]
  },
  {
    name: 'directory',
    title: 'Directory',
    items: [
      { to: '/entries', label: 'Entries' },
      { to: '/search', label: 'Search' },
      { to: '/bulk', label: 'Bulk operations' },
      { to: '/compare', label: 'Compare' }
    ]
  },
  {
    name: 'administration',
    title: 'Administration',
    items: [
      { to: '/acl', label: 'ACL rules' },
      { to: '/schema', label: 'Schema' },
      { to: '/config', label: 'Config' },
      { to: '/logs', label: 'Logs' }
    ]
  }
];

/** Returns the name of the section that a page belongs to. */
export function sectionOf(pathname) {
  const page = `/${pathname.split('/')[1]}`;
  return sections.find(({ items }) => items.some(({ to }) => to === page))?.name ?? 'daily';
}
