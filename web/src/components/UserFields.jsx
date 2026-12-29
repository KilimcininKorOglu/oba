import { useEffect, useRef, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import api from '../api/client';
import EntrySelect from './EntrySelect';
import PersonPhoto from './PersonPhoto';
import { Button, TextField } from './controls';
import { useToast } from '../context/ToastContext';
import { departmentFilter } from '../utils/department';
import { entryName } from '../utils/dn';
import { readPhoto } from '../utils/photo';
import { addressFields, contactFields, hasLinuxAccount, linuxFields, workFields } from '../utils/userFields';

const maxDepartments = 500;

/** A part of the form that is open from the start when it has a value. */
function Section({ title, filled, children }) {
  const [open] = useState(filled);
  // The browser cannot show an error on a field that is not visible.
  const show = (e) => { e.currentTarget.open = true; };
  return (
    <details open={open} onInvalidCapture={show} className="group border-t border-line">
      <summary className="flex h-12 list-none items-center gap-2 font-semibold [&::-webkit-details-marker]:hidden">
        <ChevronRight className="size-5 text-muted transition-transform duration-100 group-open:rotate-90" aria-hidden="true" />
        {title}
      </summary>
      <div className="space-y-5 pt-1 pb-5">{children}</div>
    </details>
  );
}

export function PhotoField({ photo, name, onChange }) {
  const { showToast } = useToast();
  const input = useRef(null);

  const choose = async (e) => {
    const [file] = e.target.files;
    e.target.value = ''; // So that the same file can be chosen again.
    if (!file) return;
    try {
      onChange(await readPhoto(file));
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  return (
    <div role="group" aria-label="Photo" className="flex items-center gap-4">
      <PersonPhoto photo={photo} name={name} className="size-18 text-xl" />
      <input ref={input} type="file" accept="image/*" aria-label="Photo file" className="hidden" onChange={choose} />
      <Button onClick={() => input.current.click()}>{photo ? 'Change photo' : 'Add photo'}</Button>
      {photo && <Button variant="dangerQuiet" onClick={() => onChange(null)}>Remove photo</Button>}
    </div>
  );
}

/** Suggests the departments, and takes every other text too. */
function DepartmentField({ base, value, onChange }) {
  const { showToast } = useToast();
  const [departments, setDepartments] = useState([]);

  useEffect(() => {
    let current = true;
    api.searchEntries({ baseDN: base, scope: 'sub', filter: departmentFilter, attributes: 'cn', limit: maxDepartments }).then(
      ({ entries }) => { if (current) setDepartments(entries); },
      (err) => { if (current) showToast(err.message, 'error'); }
    );
    return () => { current = false; };
  }, [base, showToast]);

  const choose = (text) => {
    const wanted = text.trim().toLowerCase();
    onChange(text, departments.find(({ dn }) => entryName(dn).toLowerCase() === wanted)?.dn);
  };

  return (
    <>
      <TextField label="Department" optional list="departments" value={value} onChange={(e) => choose(e.target.value)} />
      <datalist id="departments">
        {departments.map(({ dn }) => <option key={dn} value={entryName(dn)} />)}
      </datalist>
    </>
  );
}

/** The optional fields of a user. `onChange` takes the changed fields by their names. */
export default function UserFields({ form, baseDN, onChange, onDepartment }) {
  const isFilled = (fields) => fields.some(({ name }) => form[name]);
  const isLinux = hasLinuxAccount(form);
  const inputs = (fields) => fields.map(({ name, required, ...field }) => (
    <TextField
      key={name}
      {...field}
      required={required && isLinux}
      optional={!(required && isLinux)}
      value={form[name]}
      onChange={(e) => onChange({ [name]: e.target.value })}
    />
  ));

  return (
    <div className="border-b border-line">
      <Section title="Contact" filled={isFilled(contactFields)}>{inputs(contactFields)}</Section>
      <Section title="Work" filled={isFilled(workFields) || !!form.departmentNumber || !!form.manager}>
        {inputs(workFields)}
        <DepartmentField base={`ou=groups,${baseDN}`} value={form.departmentNumber} onChange={onDepartment} />
        <EntrySelect
          label="Manager"
          base={`ou=users,${baseDN}`}
          objectClass="person"
          value={form.manager ? [form.manager] : []}
          onChange={(selected) => onChange({ manager: selected.at(-1) ?? '' })}
          placeholder="Select a manager"
        />
      </Section>
      <Section title="Address" filled={isFilled(addressFields)}>{inputs(addressFields)}</Section>
      <Section title="Linux account" filled={isLinux}>{inputs(linuxFields)}</Section>
    </div>
  );
}
