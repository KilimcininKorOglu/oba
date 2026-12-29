import { useState } from 'react';
import { CheckCircle, XCircle } from 'lucide-react';
import api from '../api/client';
import Page from '../components/Page';
import { Button, CheckField } from '../components/controls';
import { useToast } from '../context/ToastContext';
import { buttonClass } from '../utils/styles';

const sampleOperations = `[
  {
    "operation": "add",
    "dn": "uid=user1,ou=users,dc=example,dc=com",
    "attributes": {
      "objectClass": ["inetOrgPerson"],
      "uid": ["user1"],
      "cn": ["User One"],
      "sn": ["One"]
    }
  }
]`;

/** Returns the operations in a JSON text. */
function parseOperations(text) {
  let operations;
  try {
    operations = JSON.parse(text);
  } catch (err) {
    throw new Error(`Invalid JSON: ${err.message}`, { cause: err });
  }
  if (!Array.isArray(operations)) throw new Error('The operations must be a JSON array');
  if (operations.length === 0) throw new Error('There are no operations to run');
  return operations;
}

function Results({ results: { success, succeeded, failed, results } }) {
  return (
    <section aria-live="polite">
      <h2 className="mb-1 text-xl font-bold">{success ? 'All operations succeeded' : 'Some operations failed'}</h2>
      <p className="mb-3 text-muted">{succeeded} succeeded, {failed} failed</p>
      <ul>
        {results?.map((result, i) => {
          const Icon = result.success ? CheckCircle : XCircle;
          return (
            <li key={i} className="flex gap-3 border-t border-line py-3">
              <Icon
                className={`mt-0.5 size-5 shrink-0 ${result.success ? 'text-good' : 'text-alert'}`}
                aria-label={result.success ? 'Succeeded' : 'Failed'}
              />
              <div className="min-w-0">
                <p className="break-all"><span className="font-semibold">{result.operation}</span> {result.dn}</p>
                {result.error && <p className="break-words text-alert">{result.error}</p>}
              </div>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

export default function Bulk() {
  const { showToast } = useToast();
  const [text, setText] = useState(sampleOperations);
  const [stopOnError, setStopOnError] = useState(false);
  const [running, setRunning] = useState(false);
  const [results, setResults] = useState(null);

  const handleImport = async (e) => {
    const input = e.target;
    const file = input.files?.[0];
    if (!file) return;
    try {
      setText(await file.text());
    } catch (err) {
      showToast(err.message, 'error');
    }
    input.value = ''; // So the same file can be chosen again.
  };

  const handleRun = async () => {
    setRunning(true);
    setResults(null);
    try {
      setResults(await api.bulk(parseOperations(text), stopOnError));
    } catch (err) {
      showToast(err.message, 'error');
    } finally {
      setRunning(false);
    }
  };

  return (
    <Page
      title="Bulk operations"
      actions={
        <>
          <label className={`${buttonClass()} cursor-pointer focus-within:outline-3 focus-within:outline-offset-2 focus-within:outline-(--focus)`}>
            Import JSON file
            <input type="file" accept=".json" onChange={handleImport} className="sr-only" />
          </label>
          <Button variant="primary" onClick={handleRun} disabled={running}>{running ? 'Running...' : 'Run operations'}</Button>
        </>
      }
    >
      <div className={`grid gap-8 px-4 pt-2 ${results ? '@4xl:grid-cols-2' : ''}`}>
        <div>
          <label htmlFor="operations" className="mb-1.5 block font-medium">Operations (JSON)</label>
          <textarea
            id="operations"
            value={text}
            onChange={(e) => setText(e.target.value)}
            spellCheck={false}
            className="block h-[max(20rem,calc(100dvh-19rem))] w-full rounded-lg border border-edge p-4 font-mono text-sm leading-6"
          />
          <CheckField label="Stop at the first error" checked={stopOnError} onChange={(e) => setStopOnError(e.target.checked)} />
        </div>
        {results && <Results results={results} />}
      </div>
    </Page>
  );
}
