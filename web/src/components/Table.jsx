import { ChevronRight } from 'lucide-react';
import Pagination from './Pagination';
import EmptyState from './EmptyState';

const cellClass = 'px-4 py-2 first:rounded-l-lg last:rounded-r-lg';

function SkeletonRows({ columns, opens }) {
  return Array.from({ length: 8 }, (_, row) => (
    <tr key={row} className="h-14.5 border-t border-line">
      {columns.map((column, i) => (
        <td key={i} className={`${cellClass} ${column.className ?? ''}`}>
          <span className={`block h-4 rounded-sm bg-line ${row % 2 ? 'w-2/3' : 'w-1/2'}`} />
        </td>
      ))}
      {opens && <td />}
    </tr>
  ));
}

function Row({ row, index, columns, selected, onOpen }) {
  // The button in the first cell serves the keyboard, the whole row serves the mouse.
  const handleClick = (e) => {
    if (!e.target.closest('a, button')) onOpen(row, index);
  };
  const content = (column, i) => {
    const value = column.render(row, index);
    if (i > 0 || !onOpen) return value;
    return (
      <button type="button" aria-pressed={selected} onClick={() => onOpen(row, index)} className="block w-full rounded-sm text-left">
        {value}
      </button>
    );
  };
  return (
    <tr
      onClick={onOpen && handleClick}
      className={`h-14.5 border-t border-line ${onOpen ? 'cursor-pointer' : ''} ${selected ? 'bg-section-tint' : 'hover:bg-pane'}`}
    >
      {columns.map((column, i) => (
        <td key={i} className={`${cellClass} ${column.className ?? ''}`}>{content(column, i)}</td>
      ))}
      {onOpen && (
        <td className={`${cellClass} w-10 text-edge`}><ChevronRight className="size-5" aria-hidden="true" /></td>
      )}
    </tr>
  );
}

function Head({ columns, opens }) {
  return (
    <thead>
      <tr className="text-left text-sm text-muted">
        {columns.map((column, i) => (
          <th key={i} scope="col" className={`h-10 px-4 font-normal ${column.className ?? ''}`}>{column.header}</th>
        ))}
        {opens && <td />}
      </tr>
    </thead>
  );
}

/**
 * A list with a title for each column. `onOpen(row, index)` makes the whole row
 * clickable. While it loads, it shows rows of the same height or the old rows.
 */
export default function Table({ label, columns, data = [], rowKey, loading, openKey, onOpen, empty, pagination, onPageChange }) {
  const count = data.length;
  if (!loading && count === 0) return <EmptyState {...empty} />;

  return (
    <div aria-busy={loading} className={`transition-opacity duration-150 ${loading && count > 0 ? 'opacity-60' : ''}`}>
      <div className="overflow-x-auto">
        <table aria-label={label} className="w-full">
          <Head columns={columns} opens={!!onOpen} />
          <tbody>
            {count === 0 && <SkeletonRows columns={columns} opens={!!onOpen} />}
            {data.map((row, i) => {
              const key = rowKey(row, i);
              return <Row key={key} row={row} index={i} columns={columns} selected={key === openKey} onOpen={onOpen} />;
            })}
          </tbody>
        </table>
      </div>
      {pagination && count > 0 && <Pagination pagination={pagination} count={count} onPageChange={onPageChange} />}
    </div>
  );
}
