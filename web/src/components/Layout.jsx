import { useEffect, useState } from 'react';
import { Outlet, useLocation } from 'react-router-dom';
import { Menu } from 'lucide-react';
import Sidebar from './Sidebar';
import Toast from './Toast';
import { sectionOf } from '../utils/sections';

/**
 * The frame of every page: the menu, and beside it the page. The header of the page
 * and the edge along the menu have the color of the section, so they are one shape
 * with the active tab. On a narrow screen the menu opens over the page.
 */
export default function Layout() {
  const { pathname } = useLocation();
  const [menuOpen, setMenuOpen] = useState(false);

  useEffect(() => {
    if (!menuOpen) return undefined;
    const closeOnEscape = (e) => { if (e.key === 'Escape') setMenuOpen(false); };
    document.addEventListener('keydown', closeOnEscape);
    return () => document.removeEventListener('keydown', closeOnEscape);
  }, [menuOpen]);

  return (
    <div data-section={sectionOf(pathname)} className="flex h-dvh bg-petrol">
      {menuOpen && (
        <div className="fixed inset-0 z-30 bg-ink/60 lg:hidden" onClick={() => setMenuOpen(false)} />
      )}
      <Sidebar open={menuOpen} onClose={() => setMenuOpen(false)} />
      <main className="relative flex min-w-0 flex-1 flex-col bg-white lg:border-l-8 lg:border-section">
        <button
          type="button"
          aria-label="Open menu"
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen(true)}
          className="absolute top-3 left-3 z-10 grid size-11 place-items-center rounded-lg lg:hidden"
        >
          <Menu className="size-6" aria-hidden="true" />
        </button>
        <Outlet />
      </main>
      <Toast />
    </div>
  );
}
