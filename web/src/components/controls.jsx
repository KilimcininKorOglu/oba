import { buttonClass, inputClass } from '../utils/styles';

export function Button({ variant, className = '', type = 'button', ...props }) {
  return <button type={type} className={`${buttonClass(variant)} ${className}`} {...props} />;
}

/** A button that shows only an icon. The label is its name for everybody who does not see it. */
export function IconButton({ icon, label, danger = false, className = '', ...props }) {
  const Icon = icon;
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      className={`grid size-10 shrink-0 place-items-center rounded-lg text-muted transition-colors duration-100 disabled:opacity-35 ${
        danger ? 'enabled:hover:bg-alert enabled:hover:text-white' : 'enabled:hover:bg-section enabled:hover:text-ink'
      } ${className}`}
      {...props}
    >
      <Icon className="size-5" aria-hidden="true" />
    </button>
  );
}

/** Gives one input its label. */
export function Field({ label, optional = false, children }) {
  return (
    <label className="block">
      <span className="mb-1.5 block font-medium">
        {label}
        {optional && <span className="font-normal text-muted"> (optional)</span>}
      </span>
      {children}
    </label>
  );
}

export function TextField({ label, optional, className = '', ...props }) {
  return (
    <Field label={label} optional={optional}>
      <input type="text" className={`${inputClass} ${className}`} {...props} />
    </Field>
  );
}

export function SelectField({ label, optional, children, ...props }) {
  return (
    <Field label={label} optional={optional}>
      <select className={inputClass} {...props}>{children}</select>
    </Field>
  );
}

export function CheckField({ label, ...props }) {
  return (
    <label className="flex min-h-11 items-center gap-3">
      <input type="checkbox" className="size-5 shrink-0" {...props} />
      {label}
    </label>
  );
}

/** The two buttons at the end of a form. */
export function FormActions({ saving, saveLabel, savingLabel, onCancel, disabled = false }) {
  return (
    <div className="flex gap-3 pt-2">
      <Button type="submit" variant="primary" disabled={saving || disabled}>
        {saving ? savingLabel : saveLabel}
      </Button>
      <Button onClick={onCancel}>Cancel</Button>
    </div>
  );
}

/** Pairs of a name and a value. A pair without a value is left out. */
export function Facts({ items, className = '' }) {
  return (
    <dl className={`grid grid-cols-[minmax(6.5rem,auto)_1fr] gap-x-6 gap-y-2.5 ${className}`}>
      {items.filter(([, value]) => value !== undefined && value !== null && value !== '').map(([name, value]) => (
        <div key={name} className="contents">
          <dt className="text-muted">{name}</dt>
          <dd className="min-w-0 font-medium break-words">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
