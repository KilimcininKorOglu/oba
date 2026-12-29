import { NavLink } from 'react-router-dom';
import { X } from 'lucide-react';
import { useAuth } from '../context/AuthContext';
import { useToast } from '../context/ToastContext';
import { entryName } from '../utils/dn';
import { sections } from '../utils/sections';

const tabClass = ({ isActive }) =>
  `ml-3 flex h-10 items-center gap-3 rounded-l-lg pr-4 pl-3 transition-colors duration-100 max-lg:mr-3 max-lg:h-11 max-lg:rounded-lg ${
    isActive ? 'bg-section font-semibold text-ink' : 'text-rail hover:bg-petrol-light hover:text-white'
  }`;

function Tab({ to, label, onClick }) {
  return (
    <NavLink to={to} end={to === '/'} onClick={onClick} className={tabClass}>
      {({ isActive }) => (
        <>
          <span className={`h-4.5 w-2.5 rounded-xs ${isActive ? 'bg-ink' : 'bg-section'}`} />
          {label}
        </>
      )}
    </NavLink>
  );
}

export default function Sidebar({ open, onClose }) {
  const { user, logout } = useAuth();
  const { showToast } = useToast();

  const handleLogout = () => logout().catch(err => showToast(err.message, 'error'));

  return (
    <aside
      style={{ '--focus': '#ffffff' }}
      className={`flex w-58 shrink-0 flex-col bg-petrol text-rail max-lg:fixed max-lg:inset-y-0 max-lg:left-0 max-lg:z-40 max-lg:w-72 max-lg:transition-[translate,visibility] max-lg:duration-200 ${
        open ? '' : 'max-lg:invisible max-lg:-translate-x-full'
      }`}
    >
      <div className="flex h-20 shrink-0 items-center justify-between pr-3 pl-6">
        <span className="text-[26px] font-bold text-white">Oba</span>
        <button type="button" aria-label="Close menu" onClick={onClose} className="grid size-11 place-items-center lg:hidden">
          <X className="size-6" aria-hidden="true" />
        </button>
      </div>

      <nav aria-label="Main" className="flex-1 overflow-y-auto pb-4">
        {sections.map(({ name, title, items }) => (
          <div key={name} data-section={name} className="mb-4">
            {title && <h2 className="px-6 pt-2 pb-1.5 text-sm text-rail-quiet">{title}</h2>}
            {items.map(item => <Tab key={item.to} {...item} onClick={onClose} />)}
          </div>
        ))}
      </nav>

      <div className="flex h-16 shrink-0 items-center justify-between gap-3 pr-3 pl-6">
        <span className="truncate" title={user?.dn}>{entryName(user?.dn)}</span>
        <button type="button" onClick={handleLogout} className="h-10 shrink-0 rounded-lg px-3 hover:bg-petrol-light hover:text-white">
          Log out
        </button>
      </div>
    </aside>
  );
}
