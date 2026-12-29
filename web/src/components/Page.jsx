import Header from './Header';

/**
 * The frame of a page: the header, the content below it and an optional pane beside
 * the content. While the pane holds a form, `locked` keeps a click in the list from
 * throwing away what the person typed.
 */
export default function Page({ title, actions, header, pane, locked = false, children }) {
  return (
    <>
      <div inert={locked}>
        <Header title={title} actions={actions}>{header}</Header>
      </div>
      <div className="flex min-h-0 flex-1">
        <div
          inert={locked}
          className={`@container min-w-0 flex-1 overflow-y-auto px-2 pt-3 pb-8 transition-opacity duration-150 lg:px-4 ${locked ? 'opacity-55' : ''}`}
        >
          {children}
        </div>
        {pane}
      </div>
    </>
  );
}
