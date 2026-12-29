import { useEffect, useRef } from 'react';
import { Button } from './controls';

/**
 * Asks before an action that nobody can take back. Render it only while it is open.
 * The focus starts on Cancel, the first button.
 */
export default function ConfirmDialog({ title, message, confirmText, onClose, onConfirm }) {
  const dialog = useRef(null);

  useEffect(() => {
    if (!dialog.current.open) dialog.current.showModal();
  }, []);

  // The browser gives the focus back to the page when the dialog closes itself.
  const close = () => dialog.current.close();

  return (
    <dialog
      ref={dialog}
      onClose={onClose}
      aria-labelledby="confirm-title"
      className="m-auto w-full max-w-md rounded-xl bg-white p-6 text-ink shadow-[0_24px_64px_rgb(20_40_45/0.35)] backdrop:bg-ink/60 max-sm:mb-4 max-sm:max-w-[calc(100%-2rem)]"
    >
      <h2 id="confirm-title" className="text-xl font-bold">{title}</h2>
      <p className="mt-2 mb-6 break-words">{message}</p>
      <div className="flex justify-end gap-3">
        <Button onClick={close}>Cancel</Button>
        <Button variant="danger" onClick={() => { close(); onConfirm(); }}>{confirmText}</Button>
      </div>
    </dialog>
  );
}
