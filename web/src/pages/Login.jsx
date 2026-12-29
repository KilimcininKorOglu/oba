import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import api from '../api/client';
import { Button, TextField } from '../components/controls';
import { useAuth } from '../context/AuthContext';
import { escapeDNValue } from '../utils/dn';

export default function Login() {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const { login } = useAuth();
  const navigate = useNavigate();

  const handleSubmit = async (e) => {
    e.preventDefault();
    setError('');
    setLoading(true);

    try {
      const baseDN = await api.getBaseDN();
      const result = await login(`cn=${escapeDNValue(username)},${baseDN}`, password);
      if (result.success) {
        navigate('/');
      } else {
        setError(result.message || 'Invalid credentials');
      }
    } catch (err) {
      setError(err.message || 'Login failed');
    } finally {
      setLoading(false);
    }
  };

  return (
    <main className="grid min-h-dvh place-items-center bg-petrol p-4">
      <div className="w-full max-w-md overflow-hidden rounded-xl bg-white">
        <h1 className="bg-section px-8 py-7 text-[34px] leading-tight font-bold">Oba</h1>
        <form onSubmit={handleSubmit} className="space-y-5 px-8 pt-7 pb-9">
          {error && (
            <p role="alert" className="rounded-lg bg-alert px-4 py-3 font-medium text-white">{error}</p>
          )}
          <TextField
            label="Username"
            required
            autoFocus
            autoComplete="username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
          />
          <TextField
            label="Password"
            type="password"
            required
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
          <Button type="submit" variant="primary" disabled={loading} className="w-full">
            {loading ? 'Logging in...' : 'Log in'}
          </Button>
        </form>
      </div>
    </main>
  );
}
