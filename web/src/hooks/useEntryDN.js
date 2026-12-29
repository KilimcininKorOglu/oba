import { useLocation } from 'react-router-dom';

/**
 * Returns the DN in a path like /entries/{dn} or /entries/{dn}/edit.
 *
 * It decodes the path itself, because useParams also turns the text "%2F" in a
 * decoded name into a slash.
 */
export function useEntryDN() {
  const { pathname } = useLocation();
  return decodeURIComponent(pathname.split('/')[2]);
}
