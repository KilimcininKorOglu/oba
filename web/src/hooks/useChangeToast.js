import { useToast } from '../context/ToastContext';

/**
 * Returns a function that reports a settings change. The server saves each
 * change to its file. When it cannot, the change ends at the next restart.
 */
export function useChangeToast() {
  const { showToast } = useToast();
  return (message, answer) => {
    if (answer?.saved === false) {
      showToast(`${message}, but it is lost at the next restart: ${answer.saveError}`, 'warning');
    } else {
      showToast(message, 'success');
    }
  };
}
