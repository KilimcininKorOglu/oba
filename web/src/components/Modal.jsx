import { useEffect } from 'react';
import { X } from 'lucide-react';

export default function Modal({ isOpen, onClose, title, footer, children }) {
  useEffect(() => {
    const handleEscape = (e) => {
      if (e.key === 'Escape') onClose();
    };
    
    if (isOpen) {
      document.addEventListener('keydown', handleEscape);
      document.body.style.overflow = 'hidden';
    }
    
    return () => {
      document.removeEventListener('keydown', handleEscape);
      document.body.style.overflow = 'unset';
    };
  }, [isOpen, onClose]);

  if (!isOpen) return null;

  return (
    <div className="fixed inset-0 z-50 overflow-y-auto">
      <div 
        className="fixed inset-0 bg-black/70 transition-opacity"
        onClick={onClose}
      />
      <div className="flex min-h-full items-center justify-center p-4">
        <div className="relative bg-zinc-800 border border-zinc-700 rounded-lg shadow-xl max-w-lg w-full max-h-[90vh] flex flex-col overflow-visible">
          <div className="flex items-center justify-between p-4 border-b border-zinc-700 flex-shrink-0">
            <h3 className="text-lg font-semibold text-zinc-100">{title}</h3>
            <button
              onClick={onClose}
              className="text-zinc-400 hover:text-zinc-200 transition-colors"
            >
              <X className="w-5 h-5" />
            </button>
          </div>
          <div className="p-4 overflow-y-auto flex-1">
            {children}
          </div>
          {footer && <div className="flex justify-end gap-3 p-4 border-t border-zinc-700 flex-shrink-0">{footer}</div>}
        </div>
      </div>
    </div>
  );
}
