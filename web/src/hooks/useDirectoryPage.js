import { useState, useEffect, useCallback } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import api from '../api/client';
import { useToast } from '../context/ToastContext';
import { containsFilter } from '../utils/filter';
import { pageOf, readOffset } from '../utils/params';

const pageSize = 50;

const nothing = { key: null, baseDN: '', entries: [], total: 0, hasMore: false, details: null };

/**
 * Loads one page of the entries of an organizational unit. The URL holds the page,
 * the search text and the DN of the open entry.
 *
 * `loadDetails(entries)` returns what the page shows beside the entries. It and
 * `searchAttributes` must stay the same between two renders. `attributes` names the
 * attributes to load with commas between them. The default is all.
 */
export function useDirectoryPage({ ou, objectClass, searchAttributes, attributes = '*', loadDetails }) {
  const { showToast } = useToast();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const [version, setVersion] = useState(0); // Grows with each reload
  const [page, setPage] = useState(nothing);

  const query = searchParams.get('q') || '';
  const offset = readOffset(searchParams);
  const openDN = searchParams.get('open');
  const key = JSON.stringify([query, offset, version]);

  // setSearchParams changes with each URL, so it would load the page again when an
  // entry opens. navigate stays the same.
  const showPage = useCallback((newQuery, newOffset, newOpen, options) => {
    const params = new URLSearchParams();
    if (newQuery) params.set('q', newQuery);
    if (newOffset > 0) params.set('offset', String(newOffset));
    if (newOpen) params.set('open', newOpen);
    navigate({ search: params.toString() }, options);
  }, [navigate]);

  useEffect(() => {
    let current = true; // An older answer must not replace a newer one.

    const load = async () => {
      const baseDN = await api.getBaseDN();
      const data = await api.searchEntries({
        baseDN: `ou=${ou},${baseDN}`,
        scope: 'sub',
        filter: containsFilter(objectClass, searchAttributes, query),
        attributes,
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
          showPage(query, Math.floor((loaded.total - 1) / pageSize) * pageSize, null, { replace: true });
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
  }, [ou, objectClass, searchAttributes, attributes, loadDetails, query, offset, key, showPage, showToast]);

  const reload = () => setVersion(v => v + 1);

  /** Makes a change, reports its result and shows the page again. */
  const run = async (change, message) => {
    try {
      await change();
      showToast(message, 'success');
      reload();
    } catch (err) {
      showToast(err.message, 'error');
    }
  };

  return {
    ...page,
    query,
    loading: page.key !== key,
    openEntry: page.entries.find(entry => entry.dn === openDN) ?? null,
    pagination: pageOf(offset, pageSize, page.total, page.hasMore),
    reload,
    run,
    search: (text) => showPage(text, 0, null, { replace: true }),
    goTo: (newOffset) => showPage(query, newOffset, null),
    open: (dn) => showPage(query, offset, dn),
    close: () => showPage(query, offset, null, { replace: true })
  };
}
