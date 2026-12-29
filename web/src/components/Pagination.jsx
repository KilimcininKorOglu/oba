import { ChevronLeft, ChevronRight } from 'lucide-react';

export default function Pagination({ pagination: { offset, limit, total, hasMore }, count, onPageChange }) {
  const buttonClass = 'p-2 text-zinc-400 hover:text-zinc-100 disabled:opacity-50 disabled:cursor-not-allowed';
  return (
    <div className="flex items-center justify-between px-4 py-3 border-t border-zinc-700">
      <span className="text-sm text-zinc-400">
        Showing {offset + 1} - {Math.min(offset + count, total)} of {total}
      </span>
      <div className="flex gap-2">
        <button onClick={() => onPageChange(offset - limit)} disabled={offset === 0} className={buttonClass} title="Previous page">
          <ChevronLeft className="w-5 h-5" />
        </button>
        <button onClick={() => onPageChange(offset + limit)} disabled={!hasMore} className={buttonClass} title="Next page">
          <ChevronRight className="w-5 h-5" />
        </button>
      </div>
    </div>
  );
}
