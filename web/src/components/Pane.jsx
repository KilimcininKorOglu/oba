import { useEffect, useRef } from 'react';
import { X } from 'lucide-react';
import { IconButton } from './controls';

const wideScreen = '(min-width: 64rem)';

/**
 * Shows one item beside the list it comes from. On a narrow screen it covers the
 * page. Escape closes it, except while it holds a form, because that would lose
 * what the person typed.
 */
export default function Pane({ title, subtitle, onClose, hasForm = false, children }) {
  const heading = useRef(null);

  useEffect(() => {
    // Beside the list the focus stays in the list, so the next row is one key away.
    if (!window.matchMedia(wideScreen).matches) heading.current.focus();
  }, [title]);

  useEffect(() => {
    if (hasForm) return undefined;
    const closeOnEscape = (e) => {
      if (e.key === 'Escape' && !document.querySelector('dialog[open]')) onClose();
    };
    document.addEventListener('keydown', closeOnEscape);
    return () => document.removeEventListener('keydown', closeOnEscape);
  }, [hasForm, onClose]);

  return (
    <aside
      aria-label={title}
      className="w-100 shrink-0 animate-[pane-in_180ms_cubic-bezier(0.2,0.8,0.2,1)] overflow-y-auto bg-pane px-7 pt-6 pb-8 max-lg:fixed max-lg:inset-0 max-lg:z-20 max-lg:w-auto max-lg:px-4 xl:w-109"
    >
      <div className="mb-5 flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 ref={heading} tabIndex={-1} className="text-[26px] leading-tight font-bold break-words outline-none">{title}</h2>
          {subtitle && <p className="mt-0.5 break-words text-muted">{subtitle}</p>}
        </div>
        <IconButton icon={X} label="Close" onClick={onClose} className="-mt-1 -mr-2" />
      </div>
      {children}
    </aside>
  );
}
