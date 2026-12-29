import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom';
import { AuthProvider } from './context/AuthProvider';
import { useAuth } from './context/AuthContext';
import { ToastProvider } from './context/ToastProvider';
import Layout from './components/Layout';
import ServerUnreachable from './components/ServerUnreachable';
import Login from './pages/Login';
import Dashboard from './pages/Dashboard';
import Users from './pages/Users';
import Groups from './pages/Groups';
import OrgChart from './pages/OrgChart';
import Entries from './pages/Entries';
import EntryDetail from './pages/EntryDetail';
import EntryForm from './pages/EntryForm';
import Search from './pages/Search';
import Bulk from './pages/Bulk';
import Compare from './pages/Compare';
import ACL from './pages/ACL';
import Schema from './pages/Schema';
import Config from './pages/Config';
import Logs from './pages/Logs';

function ProtectedRoute({ children }) {
  const { state, checkSession } = useAuth();
  switch (state) {
    case 'loading':
      return null;
    case 'signedIn':
      return children;
    case 'unreachable':
      return <ServerUnreachable onRetry={checkSession} />;
    default:
      return <Navigate to="/login" />;
  }
}

function AppRoutes() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route path="/" element={<ProtectedRoute><Layout /></ProtectedRoute>}>
        <Route index element={<Dashboard />} />
        <Route path="users" element={<Users />} />
        <Route path="groups" element={<Groups />} />
        <Route path="org-chart" element={<OrgChart />} />
        <Route path="entries" element={<Entries />} />
        <Route path="entries/new" element={<EntryForm />} />
        <Route path="entries/:dn" element={<EntryDetail />} />
        <Route path="entries/:dn/edit" element={<EntryForm />} />
        <Route path="search" element={<Search />} />
        <Route path="bulk" element={<Bulk />} />
        <Route path="compare" element={<Compare />} />
        <Route path="acl" element={<ACL />} />
        <Route path="schema" element={<Schema />} />
        <Route path="config" element={<Config />} />
        <Route path="logs" element={<Logs />} />
      </Route>
    </Routes>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <AuthProvider>
        <BrowserRouter>
          <AppRoutes />
        </BrowserRouter>
      </AuthProvider>
    </ToastProvider>
  );
}
