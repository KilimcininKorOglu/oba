import { useState, useEffect, useCallback } from 'react';
import { useSearchParams } from 'react-router-dom';
import api from '../api/client';
import { useToast } from '../context/ToastContext';
import { containsFilter } from '../utils/filter';

const pageSize = 50;

const nothing = { key: null, baseDN: '', entries: [], total: 0, hasMore: false, details: null };

/**
 * Loads one page of the entries of an organizational unit. The URL holds the page
 * and the search text.
 *
 * `loadDetails(entries)` returns what the page shows beside the entries. It and
 * `searchAttributes` must stay the same between two renders.
 */
export function useDirectoryPage({ ou, objectClass, searchAttributes, loadDetails }) {
  const { showToast } = useToast();
  const [searchParams, setSearchParams] = useSearchParams();
  const [version, setVersion] = useState(0); // Grows with each reload
  const [page, setPage] = useState(nothing);

  const query = searchParams.get('q') || '';
  const offset = Math.max(0, parseInt(searchParams.get('offset'), 10) || 0);
  const key = JSON.stringify([query, offset, version]);

  const showPage = useCallback((newQuery, newOffset, options) => {
    const params = {};
    if (newQuery) params.q = newQuery;
    if (newOffset > 0) params.offset = String(newOffset);
    setSearchParams(params, options);
  }, [setSearchParams]);

  useEffect(() => {
    let current = true; // An older answer must not replace a newer one.

    const load = async () => {
      const baseDN = await api.getBaseDN();
      const data = await api.searchEntries({
        baseDN: `ou=${ou},${baseDN}`,
        scope: 'sub',
        filter: containsFilter(objectClass, searchAttributes, query),
        limit: pageSize,
        offset
      });
      const details = loadDetails ? await loadDetails(data.entries, baseDN) : null;
      return { key, baseDN, entries: data.entries, total: data.totalCount, hasMore: data.hasMore, details };
    };

    load().then(
      (loaded) => {
        if (!current) return;
        if (loaded.entries.length === 0 && loaded.total > 0) {
          // The last entry of the last page is gone.
          showPage(query, Math.floor((loaded.total - 1) / pageSize) * pageSize, { replace: true });
          return;
        }
        setPage(loaded);
      },
      (err) => {
        if (!current) return;
        showToast(err.message, 'error');
        setPage(shown => ({ ...shown, key }));
      }
    );
    return () => { current = false; };
  }, [ou, objectClass, searchAttributes, loadDetails, query, offset, key, showPage, showToast]);

  return {
    ...page,
    query,
    loading: page.key !== key,
    empty: page.entries.length === 0,
    pagination: { offset, limit: pageSize, total: page.total, hasMore: page.hasMore },
    reload: () => setVersion(v => v + 1),
    search: (text) => showPage(text, 0, { replace: true }),
    goTo: (newOffset) => showPage(query, newOffset)
  };
}
