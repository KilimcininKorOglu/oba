import { useEffect, useState } from 'react';
import api from '../api/client';
import { useToast } from '../context/ToastContext';
import { attributeValues } from '../utils/filter';

/**
 * Returns the photos of one entry, and nothing while they load. A list of entries
 * does not ask for photos, because they are much larger than all other values.
 * Another `version` loads them again.
 */
export function usePhotos(dn, version) {
  const { showToast } = useToast();
  const [loaded, setLoaded] = useState({ dn: null, photos: [] });

  useEffect(() => {
    if (!dn) return undefined;
    let current = true;
    api.searchEntries({ baseDN: dn, scope: 'base', filter: '(objectClass=*)', attributes: 'jpegPhoto' }).then(
      ({ entries }) => {
        if (current) setLoaded({ dn, photos: entries.length > 0 ? attributeValues(entries[0], 'jpegPhoto') : [] });
      },
      (err) => { if (current) showToast(err.message, 'error'); }
    );
    return () => { current = false; };
  }, [dn, version, showToast]);

  return loaded.dn === dn ? loaded.photos : [];
}
