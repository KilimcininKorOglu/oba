import { useState, useRef, useEffect, useMemo } from 'react';
import { createPortal } from 'react-dom';
import { X, ChevronDown } from 'lucide-react';
import api from '../api/client';
import { useToast } from '../context/ToastContext';
import { attributeValues, containsFilter } from '../utils/filter';
import { dnKey, entryName } from '../utils/dn';
import { inputClass } from '../utils/styles';

const maxOptions = 50;
const dropdownHeight = 300;
const minDropdownHeight = 180; // With less space below, the list opens above.

function optionLabel(entry) {
  const name = entryName(entry.dn);
  const fullName = attributeValues(entry, 'cn')[0];
  return fullName && fullName !== name ? `${fullName} (${name})` : name;
}

/** Returns the place of the list beside its button, inside the window. */
function dropdownPlace(button) {
  const rect = button.getBoundingClientRect();
  const spaceBelow = window.innerHeight - rect.bottom;
  const openAbove = spaceBelow < minDropdownHeight && rect.top > spaceBelow;
  return {
    left: rect.left,
    width: rect.width,
    ...(openAbove ? { bottom: window.innerHeight - rect.top + 4 } : { top: rect.bottom + 4 }),
    maxHeight: Math.min(dropdownHeight, (openAbove ? rect.top : spaceBelow) - 20)
  };
}

function Options({ found, selected, onToggle }) {
  if (!found) return <p className="px-3 py-2 text-muted">Loading...</p>;
  if (found.entries.length === 0) return <p className="px-3 py-2 text-muted">Nothing found</p>;
  return (
    <>
      {found.entries.map(entry => (
        <label key={entry.dn} className="flex min-h-10 cursor-pointer items-center gap-3 rounded-md px-3 hover:bg-section-tint">
          <input
            type="checkbox"
            className="size-4.5 shrink-0"
            checked={selected.has(dnKey(entry.dn))}
            onChange={() => onToggle(entry.dn)}
          />
          <span className="truncate">{optionLabel(entry)}</span>
        </label>
      ))}
      {found.hasMore && <p className="px-3 py-2 text-muted">Type a name to find the others</p>}
    </>
  );
}

/**
 * Selects entries by their DN. The server searches, because a directory can have
 * more entries than a list can show.
 */
export default function EntrySelect({ label, base, objectClass, value, onChange, placeholder }) {
  const { showToast } = useToast();
  const [place, setPlace] = useState(null); // null while the list is closed
  const [search, setSearch] = useState('');
  const [found, setFound] = useState(null); // null until the first answer
  const buttonRef = useRef(null);
  const dropdownRef = useRef(null);
  const selected = useMemo(() => new Set(value.map(dnKey)), [value]);
  const isOpen = place !== null;

  useEffect(() => {
    if (!isOpen) return undefined;
    const closeOutside = (e) => {
      if (!buttonRef.current?.contains(e.target) && !dropdownRef.current?.contains(e.target)) setPlace(null);
    };
    document.addEventListener('mousedown', closeOutside);
    return () => document.removeEventListener('mousedown', closeOutside);
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen) return undefined;
    let current = true;
    const timer = setTimeout(() => {
      api.searchEntries({
        baseDN: base,
        scope: 'sub',
        filter: containsFilter(objectClass, ['uid', 'cn', 'mail'], search),
        attributes: 'cn',
        limit: maxOptions
      }).then(
        (data) => { if (current) setFound(data); },
        (err) => { if (current) showToast(err.message, 'error'); }
      );
    }, search ? 300 : 0);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [isOpen, search, base, objectClass, showToast]);

  const toggleOpen = () => {
    setSearch('');
    setPlace(isOpen ? null : dropdownPlace(buttonRef.current));
  };

  const closeOnEscape = (e) => {
    if (e.key !== 'Escape') return;
    setPlace(null);
    buttonRef.current.focus();
  };

  const remove = (dn) => {
    const key = dnKey(dn);
    onChange(value.filter(v => dnKey(v) !== key));
  };

  const toggle = (dn) => (selected.has(dnKey(dn)) ? remove(dn) : onChange([...value, dn]));

  return (
    <div role="group" aria-label={label}>
      <p className="mb-1.5 font-medium">{label}</p>
      <button
        ref={buttonRef}
        type="button"
        aria-expanded={isOpen}
        onClick={toggleOpen}
        className={`${inputClass} flex items-center justify-between text-left`}
      >
        {placeholder}
        <ChevronDown className="size-5 text-muted" aria-hidden="true" />
      </button>

      {value.length > 0 && (
        <ul className="mt-2 max-h-56 overflow-y-auto">
          {value.map(dn => (
            <li key={dn} title={dn} className="flex min-h-10 items-center justify-between gap-2 border-b border-line pl-1 last:border-0">
              <span className="truncate">{entryName(dn)}</span>
              <button
                type="button"
                aria-label={`Remove ${entryName(dn)}`}
                onClick={() => remove(dn)}
                className="grid size-9 shrink-0 place-items-center rounded-md text-muted hover:bg-section hover:text-ink"
              >
                <X className="size-4" aria-hidden="true" />
              </button>
            </li>
          ))}
        </ul>
      )}

      {isOpen && createPortal(
        <div
          ref={dropdownRef}
          style={place}
          onKeyDown={closeOnEscape}
          className="fixed z-50 flex flex-col overflow-hidden rounded-lg bg-white shadow-[0_12px_40px_rgb(20_40_45/0.28)]"
        >
          <input
            type="search"
            autoFocus
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search by name"
            aria-label="Search by name"
            className="h-12 shrink-0 border-b border-line px-4 -outline-offset-3 placeholder:text-muted"
          />
          <div className="overflow-y-auto p-1.5">
            <Options found={found} selected={selected} onToggle={toggle} />
          </div>
        </div>,
        document.body
      )}
    </div>
  );
}
