import { useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import api from '../api/client';
import ConfirmDialog from '../components/ConfirmDialog';
import Page from '../components/Page';
import Pane from '../components/Pane';
import RuleForm from '../components/RuleForm';
import Table from '../components/Table';
import { Button, Facts } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { useChangeToast } from '../hooks/useChangeToast';

const loadACL = () => api.getACL();

const formTitles = { add: 'Add rule', edit: 'Edit rule' };

const scopes = { base: 'Only the target', one: 'One level below', subtree: 'Target and all levels below' };

const effect = ({ deny }) => (deny ? <span className="font-semibold text-alert">Deny</span> : 'Allow');
const mono = (text) => <span className="font-mono text-sm break-all">{text}</span>;

const columns = [
  { header: 'Order', className: 'w-18', render: (_, i) => i + 1 },
  { header: 'Subject', render: ({ subject }) => mono(subject) },
  { header: 'Target', className: 'hidden @xl:table-cell', render: ({ target }) => mono(target) },
  { header: 'Effect', className: 'w-22', render: effect },
  { header: 'Rights', className: 'hidden @3xl:table-cell', render: ({ rights }) => rights?.join(', ') }
];

function DefaultPolicy({ policy, onChange }) {
  return (
    <div role="group" aria-label="Without a matching rule" className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 pt-1 pb-4">
      <span className="font-medium">Without a matching rule</span>
      <div className="flex rounded-lg ring-1 ring-edge ring-inset">
        {['allow', 'deny'].map(choice => (
          <button
            key={choice}
            type="button"
            aria-pressed={policy === choice}
            onClick={() => onChange(choice)}
            className={`h-11 rounded-lg px-5 font-semibold capitalize ${policy === choice ? 'bg-section-tint ring-2 ring-ink ring-inset' : 'text-muted hover:text-ink'}`}
          >
            {choice}
          </button>
        ))}
      </div>
    </div>
  );
}

function RuleDetails({ rule, index, count, loading, onEdit, onMove, onDelete }) {
  return (
    <>
      <Facts
        items={[
          ['Effect', effect(rule)],
          ['Subject', mono(rule.subject)],
          ['Target', mono(rule.target)],
          ['Scope', scopes[rule.scope] ?? rule.scope],
          ['Rights', rule.rights?.join(', ')],
          ['Attributes', rule.attributes?.join(', ')]
        ]}
      />
      <div className="mt-7 grid grid-cols-2 gap-2.5">
        <Button disabled={loading || index === 0} onClick={() => onMove(-1)}>Move up</Button>
        <Button disabled={loading || index === count - 1} onClick={() => onMove(1)}>Move down</Button>
        <Button onClick={onEdit}>Edit rule</Button>
        <Button variant="dangerQuiet" onClick={onDelete}>Delete rule</Button>
      </div>
    </>
  );
}

export default function ACL() {
  const { showToast } = useToast();
  const showChange = useChangeToast();
  const [searchParams, setSearchParams] = useSearchParams();
  const { data: acl, loading, reload } = useAnswer(loadACL);
  const [form, setForm] = useState(null); // add or edit
  const [toDelete, setToDelete] = useState(null);

  const rules = acl?.rules ?? [];
  const openIndex = Number(searchParams.get('rule')) - 1; // -1 without an open rule
  const openRule = rules[openIndex];

  const open = (index) => setSearchParams({ rule: String(index + 1) }, { replace: true });
  const close = () => setSearchParams({}, { replace: true });
  const closeForm = () => setForm(null);

  /** Makes a change, reports it and returns whether it worked. */
  const run = async (change) => {
    try {
      await change();
      return true;
    } catch (err) {
      showToast(err.message, 'error');
      return false;
    } finally {
      reload();
    }
  };

  const handleSave = async (rule) => {
    const saved = await run(async () => (
      form === 'edit'
        ? showChange('Rule updated', await api.updateACLRule(openIndex, rule))
        : showChange('Rule added', await api.addACLRule(rule))
    ));
    if (saved) closeForm();
    return saved;
  };

  const handleMove = async (step) => {
    // The rule is in the list at every moment, because without a deny rule everybody
    // could read what it protects. A failure leaves it there twice.
    const [copyIndex, oldIndex] = step < 0 ? [openIndex - 1, openIndex + 1] : [openIndex + 2, openIndex];
    const moved = await run(async () => {
      await api.addACLRule(openRule, copyIndex);
      showChange('Rule moved', await api.deleteACLRule(oldIndex));
    });
    if (moved) open(openIndex + step);
  };

  const handleDelete = async () => {
    if (await run(async () => showChange('Rule deleted', await api.deleteACLRule(toDelete)))) close();
  };

  const handleReload = () => run(async () => {
    await api.reloadACL();
    showToast('Rules reloaded from the file', 'success');
  });

  const paneForm = form && (
    <Pane key={form} title={formTitles[form]} hasForm onClose={closeForm}>
      <RuleForm rule={form === 'edit' ? openRule : null} onCancel={closeForm} onSave={handleSave} />
    </Pane>
  );
  const paneDetails = openRule && (
    <Pane title={`Rule ${openIndex + 1}`} onClose={close}>
      <RuleDetails
        rule={openRule}
        index={openIndex}
        count={rules.length}
        loading={loading}
        onEdit={() => setForm('edit')}
        onMove={handleMove}
        onDelete={() => setToDelete(openIndex)}
      />
    </Pane>
  );

  return (
    <Page
      title="ACL rules"
      actions={
        <>
          <Button onClick={handleReload}>Reload from file</Button>
          <Button variant="primary" onClick={() => setForm('add')}>Add rule</Button>
        </>
      }
      locked={form !== null}
      pane={paneForm || paneDetails}
    >
      {acl && (
        <DefaultPolicy
          policy={acl.defaultPolicy}
          onChange={(policy) => run(async () => showChange('Default policy updated', await api.setDefaultPolicy(policy)))}
        />
      )}
      <Table
        label="ACL rules"
        columns={columns}
        data={rules}
        rowKey={(_, i) => i}
        loading={loading}
        openKey={openIndex}
        onOpen={(_, i) => open(i)}
        empty={{ title: 'No rules', description: 'Add a rule to say who may read or change which entries.' }}
      />
      {toDelete !== null && (
        <ConfirmDialog
          title={`Delete rule ${toDelete + 1}?`}
          message="The rule will be deleted. The rules below it move up."
          confirmText="Delete rule"
          onClose={() => setToDelete(null)}
          onConfirm={handleDelete}
        />
      )}
    </Page>
  );
}
