import { useToast } from '../context/ToastContext';

/**
 * Returns a function that reports a settings change. The server stores each
 * change and also writes it to its file. When it cannot, only the file is behind.
 */
export function useChangeToast() {
  const { showToast } = useToast();
  return (message, answer) => {
    if (answer?.saved === false) {
      showToast(`${message}, but the file on the server does not show it: ${answer.saveError}`, 'warning');
    } else {
      showToast(message, 'success');
    }
  };
}
