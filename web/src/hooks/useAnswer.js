import { useState, useEffect } from 'react';
import { useToast } from '../context/ToastContext';

/**
 * Calls `load` and returns its answer as `data`, which is null before the first
 * answer. A new `load` calls again, so wrap it in useCallback. An older answer never
 * replaces a newer one, and the last data stays while the next answer is on its way.
 */
export function useAnswer(load) {
  const { showToast } = useToast();
  const [version, setVersion] = useState(0); // Grows with each reload
  const [answer, setAnswer] = useState({ load: null, version: 0, data: null });

  useEffect(() => {
    let current = true;
    load().then(
      (data) => { if (current) setAnswer({ load, version, data }); },
      (err) => {
        if (!current) return;
        showToast(err.message, 'error');
        // After a failed reload the page keeps its data, but never the data of another question.
        setAnswer(shown => ({ load, version, data: shown.load === load ? shown.data : null }));
      }
    );
    return () => { current = false; };
  }, [load, version, showToast]);

  return {
    data: answer.data,
    loading: answer.load !== load || answer.version !== version,
    reload: () => setVersion(v => v + 1)
  };
}
