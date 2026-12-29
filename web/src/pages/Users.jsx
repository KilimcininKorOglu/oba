import { useState } from 'react';
import { Link } from 'react-router-dom';
import api from '../api/client';
import ConfirmDialog from '../components/ConfirmDialog';
import MoveEntryForm from '../components/MoveEntryForm';
import Page from '../components/Page';
import Pane from '../components/Pane';
import PasswordForm from '../components/PasswordForm';
import PersonFacts from '../components/PersonFacts';
import PersonPhoto from '../components/PersonPhoto';
import SearchBox from '../components/SearchBox';
import Table from '../components/Table';
import UserForm from '../components/UserForm';
import { Button, Facts } from '../components/controls';
import { useDirectoryPage } from '../hooks/useDirectoryPage';
import { usePhotos } from '../hooks/usePhotos';
import { departmentMarks } from '../utils/department';
import { dnKey, entryName, parentDN } from '../utils/dn';
import { anyValueFilter, attributeValues } from '../utils/filter';
import { linkClass } from '../utils/styles';
import { personName, textAttributes } from '../utils/userFields';

const searchAttributes = ['uid', 'cn', 'mail'];
const attributes = ['objectClass', 'uid', 'cn', 'obaDisabled', ...textAttributes].join(','); // No photos, see usePhotos.
const usersPerFilter = 10; // The DNs of a whole page do not fit in one URL.

// The page changes `member`, which only this class allows.
const groupClass = 'groupOfNames';

const formTitles = { add: 'Add user', edit: 'Edit user', password: 'Set password', move: 'Move user' };

/** Returns the groups of each user under the key of the user's DN. */
async function loadGroups(users, baseDN) {
  const parts = [];
  for (let i = 0; i < users.length; i += usersPerFilter) {
    parts.push(users.slice(i, i + usersPerFilter).map(user => user.dn));
  }
  const answers = await Promise.all(parts.map(dns => api.searchEntries({
    baseDN: `ou=groups,${baseDN}`,
    scope: 'sub',
    filter: anyValueFilter(groupClass, 'member', dns),
    attributes: 'member,businessCategory'
  })));

  const groups = new Map(users.map(user => [dnKey(user.dn), new Map()]));
  for (const group of answers.flatMap(answer => answer.entries)) {
    const members = attributeValues(group, 'member');
    const isDepartment = departmentMarks(group).length > 0;
    for (const member of members) {
      groups.get(dnKey(member))?.set(group.dn, { dn: group.dn, onlyMember: members.length === 1, isDepartment });
    }
  }
  return groups;
}

async function loadLocks(users) {
  if (users.length === 0) return new Set();
  const { accounts } = await api.getLockStatuses(users.map(user => user.dn));
  return new Set(accounts.filter(account => account.locked).map(account => account.dn));
}

async function loadDetails(users, baseDN) {
  const [groups, locked] = await Promise.all([loadGroups(users, baseDN), loadLocks(users)]);
  return { groups, locked };
}

const isUserDisabled = (user) =>
  ['true', '1', 'yes'].includes(attributeValues(user, 'obaDisabled')[0]?.toLowerCase());


function UserStatus({ locked, disabled }) {
  return (
    <span className="flex flex-wrap items-center gap-2">
      {locked && <span className="rounded-md bg-alert px-2.5 py-0.5 text-sm font-semibold text-white">Locked</span>}
      {disabled && <span className="text-off">Disabled</span>}
    </span>
  );
}

function UserDetails({ user, photos, groups, locked, disabled, onAction, onForm }) {
  return (
    <>
      {locked && (
        <div className="-mx-7 mb-6 flex items-center justify-between gap-3 bg-alert px-7 py-3.5 text-white max-lg:-mx-4 max-lg:px-4">
          <span className="text-[17px] font-semibold">Account locked</span>
          <Button variant="onAlert" onClick={() => onAction('unlock')}>Unlock account</Button>
        </div>
      )}
      <PersonPhoto photo={photos[0]} name={personName(user)} className="mb-5 size-24 text-3xl" />
      <Facts
        items={[
          ['User ID', attributeValues(user, 'uid')[0]],
          ['First name', attributeValues(user, 'givenName')[0]],
          ['Surname', attributeValues(user, 'sn')[0]],
          ['Email', attributeValues(user, 'mail')[0]],
          ['Status', disabled && 'Disabled'],
          ['Groups', groups.length > 0 && (
            <ul>
              {groups.map(({ dn }) => (
                <li key={dn}>
                  <Link to={`/groups?${new URLSearchParams({ q: entryName(dn), open: dn })}`} className={linkClass}>
                    {entryName(dn)}
                  </Link>
                </li>
              ))}
            </ul>
          )],
          ['Location', <span key="dn" className="font-mono text-sm font-normal break-all">{parentDN(user.dn)}</span>]
        ].filter(([, value]) => value)}
      />
      <PersonFacts user={user} department={groups.filter(group => group.isDepartment).map(({ dn }) => entryName(dn))[0]} />
      <div className="mt-7 grid grid-cols-2 gap-2.5">
        <Button onClick={() => onForm('password')}>Set password</Button>
        <Button onClick={() => onForm('edit')}>Edit user</Button>
        <Button onClick={() => onForm('move')}>Move user</Button>
        <Button onClick={() => onAction(disabled ? 'enable' : 'disable')}>{disabled ? 'Enable user' : 'Disable user'}</Button>
        <Button variant="dangerQuiet" onClick={() => onAction('delete')}>Delete user</Button>
      </div>
      <Link to={`/entries/${encodeURIComponent(user.dn)}`} className={`mt-6 inline-block ${linkClass}`}>
        Open directory entry
      </Link>
    </>
  );
}

/** The form that is open in the pane. */
function UserPaneForm({ form, user, photos, groups, baseDN, onCancel, onDone }) {
  switch (form) {
    case 'password':
      return <PasswordForm dn={user.dn} onCancel={onCancel} onSaved={onDone} />;
    case 'move':
      return <MoveEntryForm entry={user} kind="User" base={`ou=users,${baseDN}`} onCancel={onCancel} onMoved={onDone} />;
    default:
      return (
        <UserForm
          user={user}
          photos={photos}
          groups={groups}
          groupClass={groupClass}
          baseDN={baseDN}
          onCancel={onCancel}
          onSaved={onDone}
        />
      );
  }
}

/** Shows one user, or a form for this user, or without a user the form for a new one. */
function UserPane({ user, form, photos, groups, locked, disabled, baseDN, onAction, onForm, onClose, onDone }) {
  const closeForm = () => onForm(null);
  if (form) {
    return (
      <Pane title={formTitles[form]} subtitle={user && personName(user)} hasForm onClose={closeForm}>
        <UserPaneForm form={form} user={user} photos={photos} groups={groups} baseDN={baseDN} onCancel={closeForm} onDone={onDone} />
      </Pane>
    );
  }
  return (
    <Pane title={personName(user)} onClose={onClose}>
      <UserDetails user={user} photos={photos} groups={groups} locked={locked} disabled={disabled} onAction={onAction} onForm={onForm} />
    </Pane>
  );
}

export default function Users() {
  const { baseDN, entries: users, details, loading, openEntry, query, pagination, reload, run, search, goTo, open, close } =
    useDirectoryPage({ ou: 'users', objectClass: 'person', searchAttributes, attributes, loadDetails });
  const [form, setForm] = useState(null); // The open form: a key of formTitles
  const [toDelete, setToDelete] = useState(null);

  // The details come with the users, so they exist for each user that the page shows.
  const groupsOf = (user) => [...details.groups.get(dnKey(user.dn)).values()];
  const isLocked = (user) => details.locked.has(user.dn);
  const stateOf = (user) => (user
    ? { groups: groupsOf(user), locked: isLocked(user), disabled: isUserDisabled(user) }
    : { groups: [] });

  const finishForm = () => {
    setForm(null);
    reload();
  };

  const actions = {
    unlock: (user) => run(() => api.unlockEntry(user.dn), 'Account unlocked'),
    enable: (user) => run(() => api.enableEntry(user.dn), 'User enabled'),
    disable: (user) => run(() => api.disableEntry(user.dn), 'User disabled'),
    delete: setToDelete
  };

  const columns = [
    {
      header: 'Name',
      render: (user) => (
        <>
          <span className={`block font-semibold ${isUserDisabled(user) ? 'text-off' : ''}`}>{personName(user)}</span>
          <span className="block text-sm text-muted">{attributeValues(user, 'uid')[0]}</span>
        </>
      )
    },
    { header: 'Email', className: 'hidden @2xl:table-cell', render: (user) => attributeValues(user, 'mail')[0] },
    {
      header: 'Groups',
      className: 'hidden @4xl:table-cell',
      render: (user) => groupsOf(user).map(({ dn }) => entryName(dn)).join(', ')
    },
    { header: 'Status', className: 'w-28', render: (user) => <UserStatus locked={isLocked(user)} disabled={isUserDisabled(user)} /> }
  ];

  const paneUser = form === 'add' ? null : openEntry;
  const photos = usePhotos(paneUser?.dn, users);
  const isPaneOpen = form === 'add' || openEntry !== null;
  const pane = isPaneOpen && (
    <UserPane
      key={`${paneUser?.dn} ${form}`}
      user={paneUser}
      form={form}
      photos={photos}
      {...stateOf(paneUser)}
      baseDN={baseDN}
      onAction={(action) => actions[action](paneUser)}
      onForm={setForm}
      onClose={close}
      onDone={finishForm}
    />
  );

  return (
    <Page
      title="Users"
      header={<SearchBox value={query} onSearch={search} placeholder="Search by name, user ID or email" />}
      actions={<Button variant="primary" onClick={() => setForm('add')}>Add user</Button>}
      locked={isPaneOpen && form !== null}
      pane={pane}
    >
      <Table
        label="Users"
        columns={columns}
        data={users}
        rowKey={(user) => user.dn}
        loading={loading}
        openKey={openEntry?.dn}
        onOpen={(user) => open(user.dn)}
        empty={{ title: 'No users found' }}
        pagination={pagination}
        onPageChange={goTo}
      />
      {toDelete && (
        <ConfirmDialog
          title="Delete this user?"
          message={`${personName(toDelete)} (${attributeValues(toDelete, 'uid')[0] ?? entryName(toDelete.dn)}) will be deleted.`}
          confirmText="Delete user"
          onClose={() => setToDelete(null)}
          onConfirm={() => run(() => api.deleteEntry(toDelete.dn), 'User deleted')}
        />
      )}
    </Page>
  );
}
