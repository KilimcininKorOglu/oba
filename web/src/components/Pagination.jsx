import { ChevronLeft, ChevronRight } from 'lucide-react';
import { IconButton } from './controls';

export default function Pagination({ pagination: { offset, limit, total, hasMore }, count, onPageChange }) {
  const onlyPage = offset === 0 && !hasMore;
  return (
    <div className="flex min-h-14 items-center justify-between border-t border-line px-4 text-muted">
      <span>{offset + 1} to {Math.min(offset + count, total)} of {total}</span>
      {!onlyPage && (
        <div className="flex gap-1">
          <IconButton icon={ChevronLeft} label="Previous page" disabled={offset === 0} onClick={() => onPageChange(offset - limit)} />
          <IconButton icon={ChevronRight} label="Next page" disabled={!hasMore} onClick={() => onPageChange(offset + limit)} />
        </div>
      )}
    </div>
  );
}
