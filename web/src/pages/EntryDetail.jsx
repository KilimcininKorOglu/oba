import { useState, useCallback } from 'react';
import { useNavigate, Link } from 'react-router-dom';
import api from '../api/client';
import BinaryValue from '../components/BinaryValue';
import Breadcrumbs from '../components/Breadcrumbs';
import ConfirmDialog from '../components/ConfirmDialog';
import EmptyState from '../components/EmptyState';
import Page from '../components/Page';
import Pane from '../components/Pane';
import PasswordForm from '../components/PasswordForm';
import RenameEntryForm from '../components/RenameEntryForm';
import { Button } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { useEntryDN } from '../hooks/useEntryDN';
import { isBinary } from '../utils/attributeValue';
import { formatDate } from '../utils/dateFormat';
import { entryName, parentDN } from '../utils/dn';
import { buttonClass } from '../utils/styles';

const timestampAttributes = [
  'createtimestamp', 'modifytimestamp', 'pwdchangedtime', 'pwdlockouttime',
  'pwdfailuretime', 'pwdaccountlockedtime', 'pwdstarttime', 'pwdendtime',
  'pwdlastlogon', 'pwdlastsuccess', 'lastlogon', 'lastlogontimestamp'
];

const personClasses = ['person', 'inetorgperson', 'organizationalperson', 'account'];

/** Returns a GeneralizedTime value (20260131000000Z) as a person reads it, or null. */
function readableTime(attribute, value) {
  if (!timestampAttributes.includes(attribute.toLowerCase())) return null;
  const match = value.match(/^(\d{4})(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})(?:\.\d+)?Z?$/);
  if (!match) return null;
  const [year, month, ...rest] = match.slice(1).map(Number);
  return formatDate(new Date(Date.UTC(year, month - 1, ...rest)));
}

function hasPassword({ attributes = {} }) {
  return Boolean(attributes.userPassword) ||
    (attributes.objectClass ?? []).some(name => personClasses.includes(name.toLowerCase()));
}

function Value({ name, value }) {
  if (isBinary(value)) return <BinaryValue name={name} value={value} />;
  if (name === 'userPassword') return <p>********</p>;
  const time = readableTime(name, value);
  return (
    <p className="break-all">
      {value}
      {time && <span className="font-sans text-muted"> ({time})</span>}
    </p>
  );
}

function Attributes({ attributes }) {
  return (
    <dl className="px-4">
      {Object.entries(attributes).map(([name, values]) => (
        <div key={name} className="grid gap-x-6 border-t border-line py-3 @2xl:grid-cols-[14rem_minmax(0,1fr)]">
          <dt className="font-semibold break-all">{name}</dt>
          <dd className="space-y-1 font-mono text-sm leading-6">
            {values.map((value, i) => <Value key={i} name={name} value={value} />)}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function Skeleton() {
  return (
    <div aria-label="Loading" className="px-4">
      {[1, 2, 3, 4, 5, 6].map(i => (
        <div key={i} className="flex gap-6 border-t border-line py-4">
          <span className="h-4 w-40 rounded-sm bg-line" />
          <span className="h-4 w-64 rounded-sm bg-line" />
        </div>
      ))}
    </div>
  );
}

function EntryPane({ form, dn, onClose, onMoved }) {
  return (
    <Pane title={form === 'move' ? 'Move entry' : 'Set password'} subtitle={entryName(dn)} hasForm onClose={onClose}>
      {form === 'move'
        ? <RenameEntryForm dn={dn} onCancel={onClose} onMoved={onMoved} />
        : <PasswordForm dn={dn} onCancel={onClose} onSaved={onClose} />}
    </Pane>
  );
}

export default function EntryDetail() {
  const dn = useEntryDN();
  const navigate = useNavigate();
  const { showToast } = useToast();
  const [form, setForm] = useState(null); // password or move
  const [showDelete, setShowDelete] = useState(false);

  const load = useCallback(() => api.getEntry(dn), [dn]);
  const { data: entry, loading } = useAnswer(load);

  const showParent = () => navigate(`/entries?${new URLSearchParams({ baseDN: parentDN(dn) })}`);
  const closeForm = () => setForm(null);

  const handleDelete = async () => {
    try {
      await api.deleteEntry(dn);
      showToast('Entry deleted', 'success');
      showParent();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const actions = entry && (
    <>
      <Button variant="dangerQuiet" onClick={() => setShowDelete(true)}>Delete entry</Button>
      <Button onClick={() => setForm('move')}>Move entry</Button>
      {hasPassword(entry) && <Button onClick={() => setForm('password')}>Set password</Button>}
      <Link to={`/entries/${encodeURIComponent(dn)}/edit`} className={buttonClass('primary')}>Edit entry</Link>
    </>
  );

  const pane = form && <EntryPane form={form} dn={dn} onClose={closeForm} onMoved={showParent} />;

  return (
    <Page title={entryName(dn)} actions={actions} pane={pane} locked={form !== null}>
      <Breadcrumbs dn={dn} />
      {entry && <Attributes attributes={entry.attributes ?? {}} />}
      {!entry && (loading ? <Skeleton /> : <EmptyState title="Entry not found" />)}
      {showDelete && (
        <ConfirmDialog
          title="Delete this entry?"
          message={`${dn} will be deleted.`}
          confirmText="Delete entry"
          onClose={() => setShowDelete(false)}
          onConfirm={handleDelete}
        />
      )}
    </Page>
  );
}
