import { useState } from 'react';
import api from '../api/client';
import { CheckField, FormActions, SelectField, TextField } from './controls';
import { useToast } from '../context/ToastContext';
import { schemaTypes } from '../utils/schemaTypes';

const newClass = ''; // The choice of a class that does not exist yet

const nameRule = {
  required: true,
  pattern: '[A-Za-z][A-Za-z0-9\\-]*',
  title: 'Start with a letter. Use only the letters a to z, digits and hyphens.'
};

/** Adds an attribute to one of the object classes `classes` or to a new one. */
export default function SchemaAttributeForm({ classes, onCancel, onAdded }) {
  const { showToast } = useToast();
  const [form, setForm] = useState({ name: '', type: 'text', singleValue: true });
  const [chosenClass, setChosenClass] = useState(classes[0] ?? newClass);
  const [className, setClassName] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e) => {
    e.preventDefault();
    setSaving(true);
    try {
      await api.addSchemaAttribute({ ...form, objectClass: chosenClass || className.trim() });
      showToast(`${form.name} added`, 'success');
      onAdded();
    } catch (err) {
      showToast(err.message, 'error');
      setSaving(false);
    }
  };

  return (
    <form onSubmit={handleSubmit} className="space-y-5">
      <TextField
        label="Name"
        autoFocus
        {...nameRule}
        placeholder="badgeNumber"
        value={form.name}
        onChange={(e) => setForm({ ...form, name: e.target.value })}
      />
      <SelectField label="Type" value={form.type} onChange={(e) => setForm({ ...form, type: e.target.value })}>
        {Object.entries(schemaTypes).map(([type, label]) => <option key={type} value={type}>{label}</option>)}
      </SelectField>
      <CheckField
        label="An entry has only one value"
        checked={form.singleValue}
        onChange={(e) => setForm({ ...form, singleValue: e.target.checked })}
      />
      {classes.length > 0 && (
        <SelectField label="Object class" value={chosenClass} onChange={(e) => setChosenClass(e.target.value)}>
          {classes.map(name => <option key={name} value={name}>{name}</option>)}
          <option value={newClass}>New object class</option>
        </SelectField>
      )}
      {chosenClass === newClass && (
        <TextField
          label="Name of the new object class"
          {...nameRule}
          placeholder="companyEmployee"
          value={className}
          onChange={(e) => setClassName(e.target.value)}
        />
      )}
      <FormActions saving={saving} saveLabel="Create attribute" savingLabel="Creating..." onCancel={onCancel} />
    </form>
  );
}
