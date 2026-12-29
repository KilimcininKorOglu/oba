const variants = {
  primary: 'bg-ink text-white hover:bg-petrol-light',
  secondary: 'bg-white text-ink ring-1 ring-inset ring-edge hover:bg-section-tint',
  danger: 'bg-alert text-white hover:bg-alert-dark',
  dangerQuiet: 'bg-white text-alert ring-1 ring-inset ring-edge hover:bg-alert hover:text-white',
  onAlert: 'bg-white text-alert-dark hover:bg-pane'
};

/** The look of a button, also for a link that looks like one. */
export const buttonClass = (variant = 'secondary') =>
  `inline-flex h-11 shrink-0 items-center justify-center gap-2 rounded-lg px-4 font-semibold whitespace-nowrap transition-colors duration-100 disabled:opacity-50 ${variants[variant]}`;

export const inputClass =
  'block h-11 w-full rounded-lg border border-edge bg-white px-3 text-ink placeholder:text-muted disabled:border-line disabled:bg-pane disabled:text-muted';

export const linkClass = 'font-semibold underline decoration-edge underline-offset-4 hover:decoration-ink';
