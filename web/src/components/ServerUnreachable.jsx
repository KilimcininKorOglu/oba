import { useState } from 'react';
import { Button } from './controls';

/** Shows that the server does not answer. The session stays, so a retry is enough. */
export default function ServerUnreachable({ onRetry }) {
  const [trying, setTrying] = useState(false);

  const handleRetry = async () => {
    setTrying(true);
    await onRetry();
    setTrying(false);
  };

  return (
    <div className="grid min-h-dvh place-items-center bg-petrol p-4">
      <div className="w-full max-w-md overflow-hidden rounded-xl bg-white">
        <h1 className="bg-alert px-8 py-6 text-2xl font-bold text-white">The server does not answer</h1>
        <div className="px-8 py-7">
          <Button variant="primary" onClick={handleRetry} disabled={trying}>Try again</Button>
        </div>
      </div>
    </div>
  );
}
