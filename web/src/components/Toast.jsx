import { X, CheckCircle, AlertCircle, AlertTriangle, Info } from 'lucide-react';
import { useToast } from '../context/ToastContext';

const icons = {
  success: CheckCircle,
  error: AlertCircle,
  warning: AlertTriangle,
  info: Info
};

export default function Toast() {
  const { toasts, removeToast } = useToast();

  return (
    <div role="status" className="fixed right-4 bottom-4 z-50 flex max-w-md flex-col-reverse gap-2 max-sm:left-4">
      {toasts.map(({ id, type, message }) => {
        const Icon = icons[type] ?? Info;
        return (
          <div
            key={id}
            className={`flex items-center gap-3 rounded-lg py-2 pr-2 pl-4 text-white shadow-[0_10px_30px_rgb(20_40_45/0.3)] ${type === 'error' ? 'bg-alert' : 'bg-ink'}`}
          >
            <Icon className="size-5 shrink-0" aria-hidden="true" />
            <span className="min-w-0 flex-1 break-words">{message}</span>
            <button
              type="button"
              aria-label="Close message"
              onClick={() => removeToast(id)}
              className="grid size-9 shrink-0 place-items-center rounded-md hover:bg-white/15"
            >
              <X className="size-4" aria-hidden="true" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
