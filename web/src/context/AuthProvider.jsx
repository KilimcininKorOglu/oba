import { useState, useEffect, useCallback } from 'react';
import api from '../api/client';
import { AuthContext } from './AuthContext';

/**
 * Holds the state of the session: `loading`, `signedIn`, `signedOut` or
 * `unreachable`. Only the answer of the server ends a session. When it does not
 * answer, the session can still be valid.
 */
export function AuthProvider({ children }) {
  const [user, setUser] = useState(null);
  const [state, setState] = useState('loading');

  const checkSession = useCallback(() =>
    api.whoAmI().then(
      (owner) => {
        setUser(owner);
        setState(owner ? 'signedIn' : 'signedOut');
      },
      () => setState('unreachable')
    ), []);

  useEffect(() => {
    checkSession();
  }, [checkSession]);

  const login = async (dn, password) => {
    const result = await api.login(dn, password);
    if (result.success) {
      setUser({ dn });
      setState('signedIn');
    }
    return result;
  };

  const logout = async () => {
    await api.logout();
    setUser(null);
    setState('signedOut');
  };

  return (
    <AuthContext.Provider value={{ user, state, checkSession, login, logout }}>
      {children}
    </AuthContext.Provider>
  );
}
