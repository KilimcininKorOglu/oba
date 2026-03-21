import { createContext, useContext, useState, useEffect } from 'react';
import api from '../api/client';

const AuthContext = createContext(null);

export function AuthProvider({ children }) {
  const [user, setUser] = useState(null);
  const [isAuthenticated, setIsAuthenticated] = useState(false);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    const userDN = localStorage.getItem('userDN');
    if (userDN) {
      fetch('/api/v1/stats', { credentials: 'include' })
        .then((res) => {
          if (res.ok) {
            setUser({ dn: userDN });
            setIsAuthenticated(true);
          } else {
            localStorage.removeItem('userDN');
          }
        })
        .catch(() => {
          localStorage.removeItem('userDN');
        })
        .finally(() => setLoading(false));
    } else {
      setLoading(false);
    }
  }, []);

  const login = async (dn, password) => {
    const result = await api.login(dn, password);
    if (result.success) {
      localStorage.setItem('userDN', dn);
      setUser({ dn });
      setIsAuthenticated(true);
    }
    return result;
  };

  const logout = async () => {
    await api.logout();
    localStorage.removeItem('userDN');
    setUser(null);
    setIsAuthenticated(false);
  };

  return (
    <AuthContext.Provider value={{ user, isAuthenticated, loading, login, logout }}>
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth() {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error('useAuth must be used within AuthProvider');
  }
  return context;
}
