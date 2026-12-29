import { useState, useEffect, useCallback } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import api from '../api/client';
import Header from '../components/Header';
import Table from '../components/Table';
import Modal from '../components/Modal';
import ConfirmDialog from '../components/ConfirmDialog';
import { useToast } from '../context/ToastContext';

const types = {
  text: 'Text',
  number: 'Whole number',
  date: 'Date (20260131000000Z)',
  boolean: 'Yes or no (TRUE, FALSE)'
};

const newClass = ''; // The choice of a class that does not exist yet
const inputClass = 'w-full px-4 py-2 bg-zinc-900 border border-zinc-700 rounded-lg text-zinc-100 placeholder-zinc-500 focus:outline-none focus:border-blue-500';
const labelClass = 'block text-sm font-medium text-zinc-300 mb-2';

export default function Schema() {
  const { showToast } = useToast();
  const [schema, setSchema] = useState(null);
  const [showForm, setShowForm] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState(null);

  const fetchSchema = useCallback(() =>
    api.getSchema().then(setSchema, err => {
      showToast(err.message, 'error');
      setSchema({ attributes: [], objectClasses: [] });
    }), [showToast]);

  useEffect(() => {
    fetchSchema();
  }, [fetchSchema]);

  const handleDelete = async () => {
    try {
      setSchema(await api.deleteSchemaDefinition(deleteTarget.oid));
      showToast(`${deleteTarget.name} deleted`, 'success');
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const deleteColumn = {
    header: 'Actions',
    render: (row) => (
      <button onClick={() => setDeleteTarget(row)} className="p-1 text-zinc-400 hover:text-red-500" title={`Delete ${row.name}`}>
        <Trash2 className="w-4 h-4" />
      </button>
    )
  };

  const attributeColumns = [
    { header: 'Name', render: (row) => <span className="font-medium text-zinc-100">{row.name}</span> },
    { header: 'Type', render: (row) => types[row.type] ?? <span className="font-mono">{row.type}</span> },
    { header: 'Values', render: (row) => (row.singleValue ? 'One' : 'Several') },
    { header: 'Object class', render: (row) => row.objectClasses.join(', ') || '-' },
    deleteColumn
  ];

  const classColumns = [
    { header: 'Name', render: (row) => <span className="font-medium text-zinc-100">{row.name}</span> },
    { header: 'Attributes', render: (row) => row.attributes.join(', ') || '-' },
    deleteColumn
  ];

  return (
    <div>
      <Header
        title="Schema"
        actions={
          <button onClick={() => setShowForm(true)} className="flex items-center gap-2 px-4 py-2 bg-blue-500 hover:bg-blue-600 text-white rounded-lg text-sm">
            <Plus className="w-4 h-4" />
            Add Attribute
          </button>
        }
      />

      <div className="bg-zinc-800 rounded-lg border border-zinc-700">
        <Table
          columns={attributeColumns}
          data={schema?.attributes}
          loading={!schema}
          emptyTitle="No attributes of your own"
          emptyDescription="Add an attribute that the standard schema does not have, such as badgeNumber."
        />
      </div>

      {schema?.objectClasses.length > 0 && (
        <>
          <h2 className="text-lg font-medium text-zinc-100 mt-8 mb-1">Object classes</h2>
          <p className="text-sm text-zinc-400 mb-4">
            To use an attribute in an entry, add its object class to the objectClass values of the entry.
          </p>
          <div className="bg-zinc-800 rounded-lg border border-zinc-700">
            <Table columns={classColumns} data={schema.objectClasses} />
          </div>
        </>
      )}

      {showForm && (
        <AttributeForm
          classes={schema?.objectClasses.map(({ name }) => name) ?? []}
          onClose={() => setShowForm(false)}
          onAdded={setSchema}
        />
      )}

      <ConfirmDialog
        isOpen={!!deleteTarget}
        onClose={() => setDeleteTarget(null)}
        onConfirm={handleDelete}
        title={`Delete ${deleteTarget?.name}`}
        message={`Delete "${deleteTarget?.name}" from the schema? The server refuses this while an entry uses it.`}
      />
    </div>
  );
}

function AttributeForm({ classes, onClose, onAdded }) {
  const { showToast } = useToast();
  const [form, setForm] = useState({ name: '', type: 'text', singleValue: true });
  const [chosenClass, setChosenClass] = useState(classes[0] ?? newClass);
  const [className, setClassName] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setSaving(true);
    try {
      onAdded(await api.addSchemaAttribute({ ...form, objectClass: chosenClass || className.trim() }));
      showToast(`${form.name} added`, 'success');
      onClose();
    } catch (err) {
      showToast(err.message, 'error');
      setSaving(false);
    }
  };

  const nameRule = {
    required: true,
    pattern: '[A-Za-z][A-Za-z0-9\\-]*',
    title: 'Start with a letter. Use only the letters a to z, digits and hyphens.'
  };

  return (
    <Modal
      isOpen
      onClose={onClose}
      title="Add Attribute"
      footer={
        <>
          <button onClick={onClose} className="px-4 py-2 text-sm text-zinc-400 hover:text-zinc-100">
            Cancel
          </button>
          <button
            type="submit"
            form="attribute-form"
            disabled={saving}
            className="px-4 py-2 text-sm bg-blue-500 hover:bg-blue-600 disabled:opacity-50 text-white rounded-lg"
          >
            Add Attribute
          </button>
        </>
      }
    >
      <form id="attribute-form" onSubmit={handleSubmit} className="space-y-4">
        <div>
          <label htmlFor="attribute-name" className={labelClass}>Name</label>
          <input
            id="attribute-name"
            type="text"
            autoFocus
            {...nameRule}
            value={form.name}
            onChange={(e) => setForm({ ...form, name: e.target.value })}
            placeholder="badgeNumber"
            className={inputClass}
          />
        </div>
        <div>
          <label htmlFor="attribute-type" className={labelClass}>Type</label>
          <select
            id="attribute-type"
            value={form.type}
            onChange={(e) => setForm({ ...form, type: e.target.value })}
            className={inputClass}
          >
            {Object.entries(types).map(([type, label]) => <option key={type} value={type}>{label}</option>)}
          </select>
        </div>
        <label className="flex items-center gap-2 text-sm text-zinc-300">
          <input
            type="checkbox"
            checked={form.singleValue}
            onChange={(e) => setForm({ ...form, singleValue: e.target.checked })}
            className="rounded border-zinc-700 bg-zinc-900"
          />
          An entry has only one value
        </label>
        {classes.length > 0 && (
          <div>
            <label htmlFor="attribute-class" className={labelClass}>Object class</label>
            <select
              id="attribute-class"
              value={chosenClass}
              onChange={(e) => setChosenClass(e.target.value)}
              className={inputClass}
            >
              {classes.map(name => <option key={name} value={name}>{name}</option>)}
              <option value={newClass}>New object class</option>
            </select>
          </div>
        )}
        {chosenClass === newClass && (
          <div>
            <label htmlFor="attribute-new-class" className={labelClass}>Name of the new object class</label>
            <input
              id="attribute-new-class"
              type="text"
              {...nameRule}
              value={className}
              onChange={(e) => setClassName(e.target.value)}
              placeholder="companyEmployee"
              className={inputClass}
            />
          </div>
        )}
      </form>
    </Modal>
  );
}
