import { useState } from 'react';
import { ServerOff } from 'lucide-react';

/** Shows that the server does not answer. The session stays, so a retry is enough. */
export default function ServerUnreachable({ onRetry }) {
  const [trying, setTrying] = useState(false);

  const handleRetry = async () => {
    setTrying(true);
    await onRetry();
    setTrying(false);
  };

  return (
    <div className="min-h-screen bg-zinc-900 flex flex-col items-center justify-center p-4 text-center">
      <ServerOff className="w-12 h-12 text-zinc-600 mb-4" />
      <h1 className="text-lg font-medium text-zinc-100 mb-6">The server does not answer</h1>
      <button
        onClick={handleRetry}
        disabled={trying}
        className="px-6 py-2 bg-blue-500 hover:bg-blue-600 disabled:opacity-50 text-white rounded-lg"
      >
        Try again
      </button>
    </div>
  );
}
