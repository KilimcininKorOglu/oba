import { useState } from 'react';
import { Link } from 'react-router-dom';
import api from '../api/client';
import ConfirmDialog from '../components/ConfirmDialog';
import GroupForm from '../components/GroupForm';
import MoveEntryForm from '../components/MoveEntryForm';
import Page from '../components/Page';
import Pane from '../components/Pane';
import SearchBox from '../components/SearchBox';
import Table from '../components/Table';
import { Button } from '../components/controls';
import { useDirectoryPage } from '../hooks/useDirectoryPage';
import { entryName, parentDN } from '../utils/dn';
import { attributeValues } from '../utils/filter';
import { linkClass } from '../utils/styles';

const searchAttributes = ['cn', 'description'];
const shownMembers = 12;

const formTitles = { add: 'Add group', edit: 'Edit group', move: 'Move group' };

const columns = [
  {
    header: 'Name',
    render: (group) => (
      <>
        <span className="block font-semibold">{entryName(group.dn)}</span>
        <span className="block text-sm text-muted">{attributeValues(group, 'description')[0]}</span>
      </>
    )
  },
  { header: 'Members', className: 'w-28', render: (group) => attributeValues(group, 'member').length },
  {
    header: 'Location',
    className: 'hidden @3xl:table-cell',
    render: (group) => <span className="font-mono text-sm break-all text-muted">{parentDN(group.dn)}</span>
  }
];

function GroupDetails({ group, onForm, onDelete }) {
  const [showAll, setShowAll] = useState(false);
  const members = attributeValues(group, 'member');
  return (
    <>
      <h3 className="mb-1 text-[17px] font-semibold">Members</h3>
      <ul>
        {(showAll ? members : members.slice(0, shownMembers)).map(dn => (
          <li key={dn} className="border-b border-line py-2 last:border-0">
            <Link to={`/entries/${encodeURIComponent(dn)}`} title={dn} className={linkClass}>{entryName(dn)}</Link>
          </li>
        ))}
      </ul>
      {!showAll && members.length > shownMembers && (
        <Button className="mt-3" onClick={() => setShowAll(true)}>Show all {members.length} members</Button>
      )}
      <h3 className="mt-6 mb-1 text-[17px] font-semibold">Location</h3>
      <p className="font-mono text-sm break-all">{parentDN(group.dn)}</p>
      <div className="mt-7 grid grid-cols-2 gap-2.5">
        <Button onClick={() => onForm('edit')}>Edit group</Button>
        <Button onClick={() => onForm('move')}>Move group</Button>
        <Button variant="dangerQuiet" onClick={onDelete}>Delete group</Button>
      </div>
      <Link to={`/entries/${encodeURIComponent(group.dn)}`} className={`mt-6 inline-block ${linkClass}`}>
        Open directory entry
      </Link>
    </>
  );
}

function GroupPaneForm({ form, group, baseDN, onCancel, onDone }) {
  if (form === 'move') {
    return <MoveEntryForm entry={group} kind="Group" base={`ou=groups,${baseDN}`} onCancel={onCancel} onMoved={onDone} />;
  }
  return <GroupForm group={group} baseDN={baseDN} onCancel={onCancel} onSaved={onDone} />;
}

/** Shows one group, or a form for this group, or without a group the form for a new one. */
function GroupPane({ group, form, baseDN, onForm, onDelete, onClose, onDone }) {
  const closeForm = () => onForm(null);
  if (form) {
    return (
      <Pane title={formTitles[form]} subtitle={group && entryName(group.dn)} hasForm onClose={closeForm}>
        <GroupPaneForm form={form} group={group} baseDN={baseDN} onCancel={closeForm} onDone={onDone} />
      </Pane>
    );
  }
  return (
    <Pane title={entryName(group.dn)} subtitle={attributeValues(group, 'description')[0]} onClose={onClose}>
      <GroupDetails group={group} onForm={onForm} onDelete={onDelete} />
    </Pane>
  );
}

export default function Groups() {
  // The page changes `member`, which only this class allows.
  const { baseDN, entries: groups, loading, openEntry, query, pagination, reload, run, search, goTo, open, close } =
    useDirectoryPage({ ou: 'groups', objectClass: 'groupOfNames', searchAttributes });
  const [form, setForm] = useState(null); // The open form: a key of formTitles
  const [toDelete, setToDelete] = useState(null);

  const finishForm = () => {
    setForm(null);
    reload();
  };

  const paneGroup = form === 'add' ? null : openEntry;
  const isPaneOpen = form === 'add' || openEntry !== null;
  const pane = isPaneOpen && (
    <GroupPane
      key={`${paneGroup?.dn} ${form}`}
      group={paneGroup}
      form={form}
      baseDN={baseDN}
      onForm={setForm}
      onDelete={() => setToDelete(paneGroup)}
      onClose={close}
      onDone={finishForm}
    />
  );

  return (
    <Page
      title="Groups"
      header={<SearchBox value={query} onSearch={search} placeholder="Search by name or description" />}
      actions={<Button variant="primary" onClick={() => setForm('add')}>Add group</Button>}
      locked={isPaneOpen && form !== null}
      pane={pane}
    >
      <Table
        label="Groups"
        columns={columns}
        data={groups}
        rowKey={(group) => group.dn}
        loading={loading}
        openKey={openEntry?.dn}
        onOpen={(group) => open(group.dn)}
        empty={{ title: 'No groups found' }}
        pagination={pagination}
        onPageChange={goTo}
      />
      {toDelete && (
        <ConfirmDialog
          title="Delete this group?"
          message={`${entryName(toDelete.dn)} will be deleted. Its members stay.`}
          confirmText="Delete group"
          onClose={() => setToDelete(null)}
          onConfirm={() => run(() => api.deleteEntry(toDelete.dn), 'Group deleted')}
        />
      )}
    </Page>
  );
}
