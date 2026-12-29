import { useState, useRef, useEffect, useMemo } from 'react';
import { createPortal } from 'react-dom';
import { X, ChevronDown, Check } from 'lucide-react';
import api from '../api/client';
import { useToast } from '../context/ToastContext';
import { attributeValues, containsFilter } from '../utils/filter';
import { dnKey, entryName } from '../utils/dn';

const maxOptions = 50;
const dropdownHeight = 250;
const minDropdownHeight = 160; // With less space below, the list opens above.

/**
 * Selects entries by their DN. The server searches, because a directory can have
 * more entries than a list can show.
 */
export default function EntrySelect({ base, objectClass, value, onChange, placeholder }) {
  const { showToast } = useToast();
  const [isOpen, setIsOpen] = useState(false);
  const [search, setSearch] = useState('');
  const [found, setFound] = useState(null); // null until the first answer
  const [dropdownStyle, setDropdownStyle] = useState({});
  const containerRef = useRef(null);
  const dropdownRef = useRef(null);
  const selected = useMemo(() => new Set(value.map(dnKey)), [value]);

  useEffect(() => {
    if (!isOpen) return undefined;
    const handleClickOutside = (e) => {
      if (!containerRef.current?.contains(e.target) && !dropdownRef.current?.contains(e.target)) {
        setIsOpen(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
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
    if (!isOpen) {
      const rect = containerRef.current.getBoundingClientRect();
      const spaceBelow = window.innerHeight - rect.bottom;
      const openAbove = spaceBelow < minDropdownHeight && rect.top > spaceBelow;
      setDropdownStyle({
        position: 'fixed',
        left: rect.left,
        width: rect.width,
        ...(openAbove ? { bottom: window.innerHeight - rect.top + 4 } : { top: rect.bottom + 4 }),
        maxHeight: Math.min(dropdownHeight, (openAbove ? rect.top : spaceBelow) - 20)
      });
      setSearch('');
    }
    setIsOpen(!isOpen);
  };

  const remove = (dn) => {
    const key = dnKey(dn);
    onChange(value.filter(v => dnKey(v) !== key));
  };

  const label = (entry) => {
    const name = entryName(entry.dn);
    const fullName = attributeValues(entry, 'cn')[0];
    return fullName && fullName !== name ? `${fullName} (${name})` : name;
  };

  return (
    <div ref={containerRef} className="relative">
      <div
        onClick={toggleOpen}
        className="min-h-[42px] max-h-40 overflow-y-auto px-3 py-2 bg-zinc-900 border border-zinc-700 rounded-md cursor-pointer flex flex-wrap gap-1 items-center"
      >
        {value.length === 0 && <span className="text-zinc-500">{placeholder}</span>}
        {value.map(dn => (
          <span key={dn} title={dn} className="inline-flex items-center gap-1 px-2 py-0.5 bg-zinc-700 text-zinc-200 text-sm rounded">
            <span className="truncate max-w-[150px]">{entryName(dn)}</span>
            <button
              type="button"
              onClick={(e) => { e.stopPropagation(); remove(dn); }}
              className="text-zinc-400 hover:text-zinc-200"
              title="Remove"
            >
              <X className="w-3 h-3" />
            </button>
          </span>
        ))}
        <ChevronDown className={`w-4 h-4 text-zinc-400 ml-auto transition-transform ${isOpen ? 'rotate-180' : ''}`} />
      </div>

      {isOpen && createPortal(
        <div
          ref={dropdownRef}
          style={dropdownStyle}
          className="z-[100] flex flex-col bg-zinc-800 border border-zinc-700 rounded-md shadow-lg overflow-hidden"
        >
          <div className="p-2 border-b border-zinc-700">
            <input
              type="text"
              autoFocus
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search..."
              className="w-full px-2 py-1 bg-zinc-900 border border-zinc-700 rounded text-zinc-100 text-sm focus:outline-none focus:border-blue-500"
            />
          </div>
          <div className="overflow-y-auto">
            {found?.entries.length === 0 && <div className="px-3 py-2 text-zinc-500 text-sm">Nothing found</div>}
            {found?.entries.map(entry => {
              const isSelected = selected.has(dnKey(entry.dn));
              return (
                <div
                  key={entry.dn}
                  onClick={() => (isSelected ? remove(entry.dn) : onChange([...value, entry.dn]))}
                  className={`px-3 py-2 cursor-pointer flex items-center gap-2 text-sm ${
                    isSelected ? 'bg-blue-500/20 text-zinc-100' : 'text-zinc-300 hover:bg-zinc-700'
                  }`}
                >
                  <div className={`w-4 h-4 border rounded flex items-center justify-center flex-shrink-0 ${
                    isSelected ? 'bg-blue-500 border-blue-500' : 'border-zinc-600'
                  }`}>
                    {isSelected && <Check className="w-3 h-3 text-white" />}
                  </div>
                  <span className="truncate">{label(entry)}</span>
                </div>
              );
            })}
            {found?.hasMore && (
              <div className="px-3 py-2 text-zinc-500 text-sm">Type a name to find the others</div>
            )}
          </div>
        </div>,
        document.body
      )}
    </div>
  );
}
