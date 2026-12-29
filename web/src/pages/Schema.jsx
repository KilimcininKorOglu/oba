import { useState } from 'react';
import { Trash2 } from 'lucide-react';
import api from '../api/client';
import ConfirmDialog from '../components/ConfirmDialog';
import Page from '../components/Page';
import Pane from '../components/Pane';
import SchemaAttributeForm from '../components/SchemaAttributeForm';
import Table from '../components/Table';
import { Button, IconButton } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { useAnswer } from '../hooks/useAnswer';
import { schemaTypes } from '../utils/schemaTypes';

const loadSchema = () => api.getSchema();

const nameColumn = { header: 'Name', render: ({ name }) => <span className="font-semibold break-all">{name}</span> };

export default function Schema() {
  const { showToast } = useToast();
  const { data: schema, loading, reload } = useAnswer(loadSchema);
  const [showForm, setShowForm] = useState(false);
  const [toDelete, setToDelete] = useState(null);

  const attributes = schema?.attributes ?? [];
  const classes = schema?.objectClasses ?? [];

  const handleDelete = async () => {
    try {
      await api.deleteSchemaDefinition(toDelete.oid);
      showToast(`${toDelete.name} deleted`, 'success');
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  const deleteColumn = {
    header: '',
    className: 'w-16',
    render: (row) => <IconButton icon={Trash2} label={`Delete ${row.name}`} danger onClick={() => setToDelete(row)} />
  };

  const attributeColumns = [
    nameColumn,
    { header: 'Type', render: ({ type }) => schemaTypes[type] ?? <span className="font-mono text-sm break-all">{type}</span> },
    { header: 'Values', className: 'hidden @2xl:table-cell', render: ({ singleValue }) => (singleValue ? 'One' : 'Several') },
    { header: 'Object class', className: 'hidden @xl:table-cell', render: ({ objectClasses }) => objectClasses.join(', ') },
    deleteColumn
  ];

  const classColumns = [
    nameColumn,
    { header: 'Attributes', render: (row) => row.attributes.join(', ') },
    deleteColumn
  ];

  const pane = showForm && (
    <Pane title="Add attribute" hasForm onClose={() => setShowForm(false)}>
      <SchemaAttributeForm
        classes={classes.map(({ name }) => name)}
        onCancel={() => setShowForm(false)}
        onAdded={() => {
          setShowForm(false);
          reload();
        }}
      />
    </Pane>
  );

  return (
    <Page
      title="Schema"
      actions={<Button variant="primary" disabled={!schema} onClick={() => setShowForm(true)}>Add attribute</Button>}
      locked={showForm}
      pane={pane}
    >
      <Table
        label="Own attributes"
        columns={attributeColumns}
        data={attributes}
        rowKey={({ oid }) => oid}
        loading={loading}
        empty={{
          title: 'No attributes of your own',
          description: 'Add an attribute that the standard schema does not have, such as badgeNumber.'
        }}
      />
      {classes.length > 0 && (
        <section className="mt-9">
          <h2 className="px-4 text-xl font-bold">Object classes</h2>
          <p className="mt-1 mb-2 max-w-prose px-4 text-muted">
            To use an attribute in an entry, add its object class to the objectClass values of the entry.
          </p>
          <Table label="Object classes" columns={classColumns} data={classes} rowKey={({ oid }) => oid} loading={loading} />
        </section>
      )}
      {toDelete && (
        <ConfirmDialog
          title={`Delete ${toDelete.name}?`}
          message="It will be removed from the schema. The server refuses this while an entry uses it."
          confirmText={`Delete ${toDelete.name}`}
          onClose={() => setToDelete(null)}
          onConfirm={handleDelete}
        />
      )}
    </Page>
  );
}
